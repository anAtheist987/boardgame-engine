package host

import (
	"os"
	"syscall"
)

// Exclude opens in this process as well as in competing bge processes.
// Never unlink the lock file. Windows releases the handle on process exit.
func tryLock(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, ErrStore
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	const sharingViolation = syscall.Errno(32)
	if err == sharingViolation {
		return nil, nil
	}
	if err != nil {
		return nil, ErrStore
	}
	return os.NewFile(uintptr(h), "serve.lock"), nil
}
