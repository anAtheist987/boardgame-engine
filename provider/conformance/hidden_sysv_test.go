//go:build aix || solaris

package conformance

import (
	"os"
	"os/exec"
	"strconv"
)

func dead(pid int) bool {
	if pid <= 1 || pid > 1<<31-1 {
		return false
	}
	_, err := os.Stat("/proc/" + strconv.Itoa(pid))
	return os.IsNotExist(err)
}

func hidden(cmd *exec.Cmd) {}
