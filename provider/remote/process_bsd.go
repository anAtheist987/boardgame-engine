//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package remote

import (
	"os/exec"
	"syscall"
)

func groupWitness(cmd *exec.Cmd) (func(int) bool, func()) {
	return func(pid int) bool {
		pgid, err := syscall.Getpgid(pid)
		if err != nil || pgid != pid {
			return false
		}
		// Only zero proves a live direct child. If Wait4 already reaped
		// the leader, invalidate the handle before Cmd.Wait closes pipes
		// so it cannot wait on a reused PID.
		var status syscall.WaitStatus
		n, err := syscall.Wait4(pid, &status, syscall.WNOHANG, nil)
		if n == pid && (status.Exited() || status.Signaled()) || err == syscall.ECHILD {
			_ = cmd.Process.Release()
		}
		return err == nil && n == 0
	}, func() {}
}
