package remote

import (
	"os/exec"
	"syscall"
	"unsafe"
)

func groupWitness(cmd *exec.Cmd) (func(int) bool, func()) {
	// Obtain the handle at clone, never by looking up a saved PID.
	fd := -1
	cmd.SysProcAttr.PidFD = &fd
	return func(pid int) bool {
			return liveLeader(pid, fd, syscall.Getpgid, childStatus)
		}, func() {
			if fd >= 0 {
				_ = syscall.Close(fd)
			}
		}
}

func liveLeader(pid, fd int, group func(int) (int, error), status func(int) (int32, error)) bool {
	if fd < 0 {
		return false
	}
	pgid, err := group(pid)
	if err != nil || pgid != pid {
		return false
	}
	// Only a live direct child authorizes group delivery. A zombie with
	// surviving descendants still pins the number but lacks that authority.
	signo, err := status(fd)
	return err == nil && signo == 0
}

func childStatus(fd int) (int32, error) {
	// waitid(P_PIDFD) checks parentage on the original handle. WNOWAIT
	// leaves reaping to Cmd.Wait. Linux siginfo_t starts with si_signo.
	const pPIDFD = 3
	var info [32]int32
	_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, pPIDFD, uintptr(fd),
		uintptr(unsafe.Pointer(&info)), syscall.WEXITED|syscall.WNOHANG|syscall.WNOWAIT, 0, 0)
	if errno != 0 {
		return 0, errno
	}
	return info[0], nil
}
