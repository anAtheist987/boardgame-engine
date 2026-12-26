package bench

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// A memory-backed journal for containers with a small /dev/shm mount.
// The controller keeps the handle live while the child opens the same
// inode. Locks, marker, index and checkpoint stay on /dev/shm.
func ramJournal(path string) *os.File {
	const memfdCreate = 319 // Linux amd64
	name := [...]byte{'b', 'g', 'e', 0}
	fd, _, errno := syscall.Syscall(memfdCreate, uintptr(unsafe.Pointer(&name[0])), 1, 0)
	if errno != 0 {
		panic(errno)
	}
	f := os.NewFile(fd, path)
	check(f.Chmod(0600))
	check(os.Symlink(fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), fd), path))
	return f
}
