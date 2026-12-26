package transport

import (
	"context"
	"crypto/rand"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	pipePrefix             = "\\\\.\\pipe\\bge-"
	pipeDuplex             = 3
	firstInstance          = 0x80000
	rejectRemote           = 8
	securityIdentification = 0x10000
	securitySQOSPresent    = 0x100000
	pipeBusy               = syscall.Errno(231)
	pipeNoData             = syscall.Errno(232)
	pipeConnected          = syscall.Errno(535)
)

var (
	kernel32    = syscall.NewLazyDLL("kernel32.dll")
	createPipe  = kernel32.NewProc("CreateNamedPipeW")
	connectPipe = kernel32.NewProc("ConnectNamedPipe")
	getResult   = kernel32.NewProc("GetOverlappedResult")
	convertSD   = syscall.NewLazyDLL("advapi32.dll").NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
)

func localAddress(addr string) bool {
	name, ok := strings.CutPrefix(addr, pipePrefix)
	if !ok || name == "" || len(addr) > 256 {
		return false
	}
	for _, r := range name {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

type pipeAddr string

func (a pipeAddr) String() string  { return string(a) }
func (a pipeAddr) Network() string { return "npipe" }

type pipeConn struct {
	*os.File
	addr pipeAddr
}

func (c *pipeConn) LocalAddr() net.Addr  { return c.addr }
func (c *pipeConn) RemoteAddr() net.Addr { return c.addr }

func connFor(h syscall.Handle, addr pipeAddr) net.Conn {
	// Only hand a connected, overlapped handle to the Go IO poller.
	return &pipeConn{os.NewFile(uintptr(h), "local stream"), addr}
}

func dialLocal(ctx context.Context, addr string) (net.Conn, error) {
	path, err := syscall.UTF16PtrFromString(addr)
	if err != nil {
		return nil, ErrBinding
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		h, err := syscall.CreateFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING,
			syscall.FILE_FLAG_OVERLAPPED|securitySQOSPresent|securityIdentification, 0)
		if err == nil {
			return connFor(h, pipeAddr(addr)), nil
		}
		if err != pipeBusy {
			return nil, ErrStream
		}
		// The listener is replacing its accepted instance. No request sent yet.
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Millisecond):
		}
	}
	return nil, ErrStream
}

type pipeListener struct {
	addr       pipeAddr
	accept     sync.Mutex
	mu         sync.Mutex
	pending    syscall.Handle
	connecting bool
	closed     bool
}

func (l *pipeListener) Addr() net.Addr { return l.addr }

func listenLocal(addr string) (net.Listener, error) {
	if addr == "" {
		addr = pipePrefix + rand.Text()
	}
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return nil, ErrStream
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, ErrStream
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return nil, ErrStream
	}
	sddl, err := syscall.UTF16PtrFromString("D:P(A;;GA;;;" + sid + ")")
	if err != nil {
		return nil, ErrStream
	}
	var sd uintptr
	ok, _, _ := convertSD.Call(uintptr(unsafe.Pointer(sddl)), 1, uintptr(unsafe.Pointer(&sd)), 0)
	if ok == 0 {
		return nil, ErrStream
	}
	defer syscall.LocalFree(syscall.Handle(sd))
	sa := syscall.SecurityAttributes{Length: uint32(unsafe.Sizeof(syscall.SecurityAttributes{})), SecurityDescriptor: sd}
	l := &pipeListener{addr: pipeAddr(addr)}
	if !l.create(&sa, firstInstance) {
		return nil, ErrStream
	}
	return l, nil
}

// The first instance establishes the DACL and fails if the name is occupied.
// Subsequent instances are created before the last handle can be released.
func (l *pipeListener) create(sa *syscall.SecurityAttributes, flags uintptr) bool {
	name, _ := syscall.UTF16PtrFromString(l.addr.String())
	h, _, _ := createPipe.Call(uintptr(unsafe.Pointer(name)), pipeDuplex|syscall.FILE_FLAG_OVERLAPPED|flags,
		rejectRemote, 255, 65536, 65536, 0, uintptr(unsafe.Pointer(sa)))
	l.pending = syscall.Handle(h)
	return l.pending != syscall.InvalidHandle
}

func (l *pipeListener) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return net.ErrClosed
	}
	l.closed = true
	if l.connecting {
		// Accept drains completion and owns closing this handle.
		_ = syscall.CancelIoEx(l.pending, nil)
		return nil
	}
	return syscall.CloseHandle(l.pending)
}

func (l *pipeListener) Accept() (net.Conn, error) {
	l.accept.Lock()
	defer l.accept.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	for !l.closed {
		h := l.pending
		var op syscall.Overlapped
		ok, _, e := connectPipe.Call(uintptr(h), uintptr(unsafe.Pointer(&op)))
		connected := ok != 0 || e == pipeConnected
		if ok == 0 && e == syscall.ERROR_IO_PENDING {
			l.connecting = true
			l.mu.Unlock()
			// Only this operation uses the handle until it completes, so
			// GetOverlappedResult can wait directly on the pipe handle.
			var transferred uint32
			ok, _, e = getResult.Call(uintptr(h), uintptr(unsafe.Pointer(&op)), uintptr(unsafe.Pointer(&transferred)), 1)
			l.mu.Lock()
			l.connecting = false
			connected = ok != 0
		}
		if l.closed {
			syscall.CloseHandle(h)
			return nil, net.ErrClosed
		}
		if !l.create(nil, 0) {
			l.closed = true
			syscall.CloseHandle(h)
			return nil, ErrStream
		}
		if connected {
			return connFor(h, l.addr), nil
		}
		syscall.CloseHandle(h)
		// An opener may have already disconnected before ConnectNamedPipe.
		if e != pipeNoData && e != syscall.ERROR_BROKEN_PIPE {
			return nil, ErrStream
		}
	}
	return nil, net.ErrClosed
}
