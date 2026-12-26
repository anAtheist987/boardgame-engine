//go:build unix

package transport

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

func localAddress(addr string) bool {
	return filepath.IsAbs(addr) && filepath.Clean(addr) == addr
}

type unixListener struct {
	*net.UnixListener
	dir  string
	once sync.Once
}

func (l *unixListener) Close() error {
	var err error
	l.once.Do(func() {
		err = l.UnixListener.Close()
		if l.dir != "" {
			_ = os.Remove(l.dir)
		}
	})
	return err
}

func listenLocal(addr string) (net.Listener, error) {
	var dir string
	if addr == "" {
		var err error
		dir, err = os.MkdirTemp("", "bge-")
		if err != nil {
			return nil, ErrStream
		}
		addr = filepath.Join(dir, "seat.sock")
	} else {
		// Keep the bind-to-chmod interval private as well.
		fi, err := os.Stat(filepath.Dir(addr))
		if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return nil, ErrBinding
		}
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: addr, Net: "unix"})
	if err != nil {
		if dir != "" {
			_ = os.Remove(dir)
		}
		return nil, ErrStream
	}
	listener := &unixListener{UnixListener: l, dir: dir}
	if os.Chmod(addr, 0600) != nil {
		listener.Close()
		return nil, ErrStream
	}
	return listener, nil
}

func dialLocal(ctx context.Context, addr string) (net.Conn, error) {
	fi, err := os.Lstat(addr)
	if err != nil || fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, ErrBinding
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", addr)
}
