package run

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

// syscall has no portable names for these newer Linux calls. MIPS
// numbers them relative to its ABI base.
func pidfdTrap(n uintptr) uintptr {
	switch runtime.GOARCH {
	case "mips", "mipsle":
		return 4000 + n
	case "mips64", "mips64le":
		return 5000 + n
	}
	return n
}

func withChild(pid int, use func(int) error) error {
	if !validPID(pid) {
		return invalid
	}
	fd, _, e := syscall.Syscall(pidfdTrap(434), uintptr(pid), 0, 0)
	if e != 0 {
		return e
	}
	defer syscall.Close(int(fd))
	return use(int(fd))
}

// waitid without reaping proves this handle names a live child. A zero
// si_signo means no exit event. Leave all reaping to Cmd.Wait or Wait4.
func liveChild(fd int) error {
	const pPIDFD = 3
	var info [16]uint64 // Linux siginfo_t, 128 bytes
	_, _, e := syscall.Syscall6(syscall.SYS_WAITID, pPIDFD, uintptr(fd), uintptr(unsafe.Pointer(&info)),
		syscall.WEXITED|syscall.WNOHANG|syscall.WNOWAIT, 0, 0)
	if e != 0 {
		return e
	}
	if info[0] != 0 {
		return os.ErrProcessDone
	}
	return nil
}

func sendKill(fd int) error {
	_, _, e := syscall.Syscall6(pidfdTrap(424), uintptr(fd), uintptr(syscall.SIGKILL), 0, 0, 0, 0)
	if e != 0 {
		return e
	}
	return nil
}

// Both operations use the same pinned handle even if Wait wins the race.
// Neither an unsupported kernel nor a vanished child permits a PID fallback.
func killChild(fd int, check, send func(int) error) error {
	if fd < 0 {
		return invalid
	}
	if err := check(fd); err != nil {
		return err
	}
	return send(fd)
}
