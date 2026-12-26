package bridge

import (
	"os"
	"syscall"
)

func SingleFile(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode().IsRegular() && st.Sys().(*syscall.Stat_t).Nlink == 1
}
