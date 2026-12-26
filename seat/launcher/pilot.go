package launcher

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"bge.invalid/engine/seat"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/wire"
)

// Only this relay type has an address in the pilot namespace. The address
// prevents accidental use of a principal endpoint. It is NOT authentication:
// the host's live, fixed grant is the only authority (DESIGN §10.1).
const delegatePipe = "\\\\.\\pipe\\bge-delegate-"

type privateListener struct {
	net.Listener
	dir  string
	once sync.Once
}

func (l *privateListener) Close() error {
	err := l.Listener.Close()
	l.once.Do(func() { _ = os.Remove(l.dir) })
	return err
}

func listenFor(role Role) (net.Listener, error) {
	if role != Delegate {
		return transport.Listen("")
	}
	if runtime.GOOS == "windows" {
		var nonce [16]byte
		rand.Read(nonce[:])
		return transport.Listen(delegatePipe + hex.EncodeToString(nonce[:]))
	}
	dir, err := os.MkdirTemp("", "bge-d-")
	if err != nil {
		return nil, ErrRelay
	}
	ln, err := transport.Listen(filepath.Join(dir, "delegate.sock"))
	if err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	return &privateListener{Listener: ln, dir: dir}, nil
}

func isDelegateEndpoint(addr string) bool {
	if runtime.GOOS == "windows" {
		value, found := strings.CutPrefix(addr, delegatePipe)
		if !found || len(value) != 32 {
			return false
		}
		_, err := hex.DecodeString(value)
		return err == nil
	}
	return filepath.IsAbs(addr) && filepath.Clean(addr) == addr && filepath.Base(addr) == "delegate.sock" &&
		strings.HasPrefix(filepath.Base(filepath.Dir(addr)), "bge-d-")
}

// PilotHandler resolves exactly once. A later change to the working directory,
// .bge-seat or environment must not redirect a preview or a pending write.
func PilotHandler() (transport.Handler, error) {
	addr, err := seat.ResolveEndpoint()
	if err != nil || !isDelegateEndpoint(addr) {
		return nil, ErrBinding
	}
	return func(ctx context.Context, req wire.Request) wire.Response {
		conn, err := transport.Dial(ctx, addr)
		if err != nil {
			return wire.Failure("NOT_YOURS")
		}
		defer conn.Close()
		return conn.Call(ctx, req)
	}, nil
}
