//go:build unix

package remote

import (
	"os"
	"os/exec"
	"syscall"
)

func start(cmd *exec.Cmd) (func(), error) {
	return startGroup(cmd, func(pgid int) { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
}

func startGroup(cmd *exec.Cmd, stop func(int)) (func(), error) {
	// setsid runs before exec. The leader cannot change groups and a
	// process outside this session cannot join, even in the host's shell.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	owned, release := groupWitness(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	child := cmd.Process
	pid := child.Pid
	return func() {
		defer release()
		stopGroup(cmd, child, pid, owned, stop)
	}, nil
}

// The command is private. Its only Wait runs after this once function
// returns, including when the timer won the race with cleanup. This pins
// the group number across the check and delivery, even if the leader exits.
func stopGroup(cmd *exec.Cmd, child *os.Process, pid int, owned func(int) bool, stop func(int)) {
	if pid <= 1 || pid > 1<<31-1 || child == nil || cmd.Process != child ||
		child.Pid != pid || cmd.ProcessState != nil || cmd.SysProcAttr == nil ||
		!cmd.SysProcAttr.Setsid || !owned(pid) {
		return
	}
	stop(pid)
}
