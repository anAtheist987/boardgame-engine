package storage

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

func lock(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, ErrStore
	}
	// A zero share mask also excludes a second handle in this process.
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err == syscall.Errno(32) {
		return nil, ErrLocked
	}
	if err != nil {
		return nil, ErrStore
	}
	return os.NewFile(uintptr(h), path), nil
}

// Windows has no directory fsync. Use write-through same-volume rename.
func syncDir(string) error { return nil }

var moveFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

func fileID(f *os.File, _ os.FileInfo) string {
	var st syscall.ByHandleFileInformation
	if syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &st) != nil || st.FileIndexHigh == 0 && st.FileIndexLow == 0 {
		return ""
	}
	return fmt.Sprintf("win:%x:%x:%x:%x:%x", st.VolumeSerialNumber, st.FileIndexHigh, st.FileIndexLow, st.CreationTime.HighDateTime, st.CreationTime.LowDateTime)
}

func replace(src, dst string) error {
	from, err := syscall.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	to, err := syscall.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	const replaceExisting, writeThrough = 1, 8
	ok, _, err := moveFileEx.Call(uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)), replaceExisting|writeThrough)
	if ok == 0 {
		return err
	}
	return nil
}
