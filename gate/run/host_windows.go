package run

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"
)

const (
	noWindow    = 0x08000000
	workerFlags = noWindow | syscall.CREATE_NEW_PROCESS_GROUP
)

var kernel = syscall.NewLazyDLL("kernel32.dll")
var security = syscall.NewLazyDLL("advapi32.dll")

func owner() (string, error) {
	tok, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer tok.Close()
	user, err := tok.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String()
}

func makeRoot(path string) error {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return invalid
	}
	sid, err := owner()
	if err != nil {
		return err
	}
	spec, _ := syscall.UTF16PtrFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")")
	var sd syscall.Handle
	ok, _, e := security.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW").Call(uintptr(unsafe.Pointer(spec)), 1, uintptr(unsafe.Pointer(&sd)), 0)
	if ok == 0 {
		return e
	}
	defer syscall.LocalFree(sd)
	sa := syscall.SecurityAttributes{SecurityDescriptor: uintptr(sd)}
	sa.Length = uint32(unsafe.Sizeof(sa))
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return syscall.CreateDirectory(p, &sa)
}

func openChecked(path string, mode privateAccess) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	access := uint32(syscall.GENERIC_READ)
	if mode == appendPrivate {
		access |= syscall.FILE_APPEND_DATA
	}
	flags := uint32(syscall.FILE_FLAG_OPEN_REPARSE_POINT)
	if mode == runRoot || mode == privateDir {
		flags |= syscall.FILE_FLAG_BACKUP_SEMANTICS
	}
	// Let the publisher replace the name while an earlier reader is open.
	// The exclusive OPEN_ALWAYS lock uses its own, unchanged sharing mode.
	const share = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE | syscall.FILE_SHARE_DELETE
	h, err := syscall.CreateFile(p, access, share, nil, syscall.OPEN_EXISTING, flags, 0)
	if err != nil {
		if err == syscall.Errno(32) || err == syscall.Errno(303) { // sharing violation or delete pending
			return nil, replaced
		}
		return nil, err
	}
	if err := checkHandle(h, mode); err != nil {
		syscall.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func checkHandle(h syscall.Handle, mode privateAccess) error {
	dir := mode == privateDir || mode == runRoot
	root := mode == runRoot
	var data syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &data); err != nil {
		return err
	}
	attr := data.FileAttributes
	if attr&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (attr&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != dir {
		return invalid
	}
	if !dir {
		if data.NumberOfLinks > 1 {
			return invalid
		}
		if data.NumberOfLinks == 0 {
			return replaced
		}
	}
	sid, err := owner()
	if err != nil {
		return err
	}
	var sd syscall.Handle
	rc, _, _ := security.NewProc("GetSecurityInfo").Call(uintptr(h), 1, 5, 0, 0, 0, 0, uintptr(unsafe.Pointer(&sd)))
	if rc != 0 {
		return syscall.Errno(rc)
	}
	defer syscall.LocalFree(sd)
	var str *uint16
	var n uint32
	ok, _, e := security.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW").Call(uintptr(sd), 1, 5, uintptr(unsafe.Pointer(&str)), uintptr(unsafe.Pointer(&n)))
	if ok == 0 {
		return e
	}
	defer syscall.LocalFree(syscall.Handle(uintptr(unsafe.Pointer(str))))
	acl := syscall.UTF16ToString(unsafe.Slice(str, n))
	flags := ""
	if dir {
		flags = "OICI"
	}
	// The root is protected. Children may have exactly its one inherited ACE.
	expected := "O:" + sid + "D:"
	if acl != expected+"P(A;"+flags+";FA;;;"+sid+")" &&
		(root || acl != expected+"AI(A;"+flags+"ID;FA;;;"+sid+")" &&
			acl != expected+"(A;"+flags+"ID;FA;;;"+sid+")") {
		return fmt.Errorf("unexpected ACL: %w", invalid)
	}
	return nil
}

func syncDir(string) error { return nil }
func tryLock(root string) (func(), error) {
	name, _ := syscall.UTF16PtrFromString(join(root, "lock"))
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err == syscall.Errno(32) {
		return nil, busy
	}
	if err != nil {
		return nil, err
	}
	return func() { syscall.CloseHandle(h) }, nil
}

func birth(h syscall.Handle) (string, error) {
	var t [4]syscall.Filetime
	if err := syscall.GetProcessTimes(h, &t[0], &t[1], &t[2], &t[3]); err != nil {
		return "", err
	}
	result, err := syscall.WaitForSingleObject(h, 0)
	if err != nil || result == 0 {
		return "", err
	}
	return fmt.Sprintf("%08x%08x", t[0].HighDateTime, t[0].LowDateTime), nil
}
func process(pid int) (string, error) {
	h, err := syscall.OpenProcess(0x101000, false, uint32(pid))
	if err == syscall.Errno(87) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(h)
	return birth(h)
}
func validIdentity(id identity) bool         { return id.PID > 0 && id.Birth != "" }
func (s *store) controllable() (bool, error) { return s.live() }
func (s *store) forceWorker() error {
	if err := s.latch("forced termination"); err != failed {
		return err
	}
	return terminate(s.j.Worker)
}
func terminate(id identity) error {
	h, err := syscall.OpenProcess(0x101001, false, uint32(id.PID))
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	if got, err := birth(h); err != nil || got != id.Birth {
		return invalid
	}
	return syscall.TerminateProcess(h, 1)
}

func jobName(token string) *uint16 {
	p, _ := syscall.UTF16PtrFromString("Global\\GateRun-" + token)
	return p
}

// The sole, non-inheritable job handle belongs to the worker until process
// exit. Closing it inside Work would kill the worker itself.
func (s *store) contain(_ *os.File) error {
	token := s.j.Token
	h, _, e := kernel.NewProc("CreateJobObjectW").Call(0, uintptr(unsafe.Pointer(jobName(token))))
	if h == 0 {
		return e
	}
	if e == syscall.ERROR_ALREADY_EXISTS {
		syscall.CloseHandle(syscall.Handle(h))
		return e
	}
	var info [36]uint32
	info[4] = 0x2000 // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, 64-bit layout
	ok, _, e := kernel.NewProc("SetInformationJobObject").Call(h, 9, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if ok == 0 {
		return e
	}
	ok, _, e = kernel.NewProc("AssignProcessToJobObject").Call(h, ^uintptr(0))
	if ok == 0 {
		return e
	}
	return nil
}
func active(token string) (int, error) {
	h, _, e := kernel.NewProc("OpenJobObjectW").Call(4, 0, uintptr(unsafe.Pointer(jobName(token))))
	if h == 0 {
		if e == syscall.ERROR_FILE_NOT_FOUND {
			return 0, nil
		}
		return 0, e
	}
	defer syscall.CloseHandle(syscall.Handle(h))
	var info [12]uint32
	ok, _, e := kernel.NewProc("QueryInformationJobObject").Call(h, 1, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), 0)
	if ok == 0 {
		return 0, e
	}
	return int(info[10]), nil
}
func treeClosed(s *store) (bool, error) {
	if s.j.Status == Unknown || s.j.Status == starting {
		return true, nil
	}
	n, err := active(s.j.Token)
	return n == 0, err
}
func command(ctx context.Context, argv []string) *exec.Cmd {
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: noWindow}
	return c
}
func execute(ctx context.Context, s *store, u Unit, out, log *os.File) error {
	c := command(ctx, u.Argv)
	c.Dir = s.dir
	c.Stdout, c.Stderr = out, log
	c.Env = append([]string{"SystemRoot=" + os.Getenv("SystemRoot")}, environment(s, u)...)
	if err := c.Run(); err != nil {
		return err
	}
	// Allow for the brief delay between process signaling and job accounting.
	deadline := time.Now().Add(time.Second)
	for {
		n, err := active(s.j.Token)
		if err != nil {
			return err
		}
		if n == 1 {
			return nil
		}
		if time.Now().After(deadline) {
			return failed
		}
		time.Sleep(15 * time.Millisecond)
	}
}
