package tablestore

import (
	"syscall"
	"unsafe"
)

var moveFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

// Both paths are siblings. Never allow a cross-volume copy/delete fallback.
func replace(from, to string) bool {
	const (
		replaceExisting = 0x1
		writeThrough    = 0x8
	)
	src, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return false
	}
	dst, err := syscall.UTF16PtrFromString(to)
	if err != nil || moveFileEx.Find() != nil {
		return false
	}
	ok, _, _ := moveFileEx.Call(uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), replaceExisting|writeThrough)
	return ok != 0
}
