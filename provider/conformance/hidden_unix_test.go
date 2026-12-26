//go:build unix && !aix && !solaris

package conformance

import (
	"os/exec"
	"syscall"
	"testing"
)

// The fixture file is data, never authority to send even signal zero.
func dead(pid int) bool {
	if pid <= 1 || pid > 1<<31-1 {
		return false
	}
	_, err := syscall.Getpgid(pid)
	return err == syscall.ESRCH
}

func hidden(cmd *exec.Cmd) {}

func TestInvalidRecordedPID(t *testing.T) {
	for _, pid := range []int{-7, -1, 0, 1} {
		if dead(pid) {
			t.Fatal("invalid PID accepted as evidence of exit")
		}
	}
}
