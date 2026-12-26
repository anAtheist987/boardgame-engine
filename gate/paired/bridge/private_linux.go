package bridge

import (
	"os"
	"syscall"
)

func MakePrivate(dir string) error {
	if os.Mkdir(dir, 0700) != nil || !Private(dir) {
		return Invalid
	}
	return nil
}

func Private(dir string) bool {
	st, err := os.Lstat(dir)
	return err == nil && st.IsDir() && st.Mode().Perm() == 0700 &&
		st.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

func PrivateChild(path string, dir bool) bool {
	if dir {
		return Private(path)
	}
	st, err := os.Lstat(path)
	return err == nil && st.Mode() == 0600 && st.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid()) && SingleFile(path)
}
