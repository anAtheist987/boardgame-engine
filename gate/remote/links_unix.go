//go:build unix

package remote

import (
	"os"
	"syscall"
)

func singleLink(_ *os.File, st os.FileInfo) bool {
	stat, ok := st.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
