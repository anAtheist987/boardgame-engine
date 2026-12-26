// Command queueworker is the Linux gaterun entry point for admitted pairs.
// StartWindow uses setsid. Bind the worker to the admitted parent even
// while the outer scheduler is draining adopted descendants.
package main

import (
	"os"
	"strconv"
	"syscall"

	"bge.invalid/engine/gate/run/cli"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "work-window":
		// Arm before binding the worker identity or starting a unit. Check the
		// expected parent afterwards to close the parent-exited-before-prctl race.
		parent, err := strconv.Atoi(os.Getenv("BGE_PEER_PARENT"))
		_, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, syscall.PR_SET_PDEATHSIG, uintptr(syscall.SIGKILL), 0, 0, 0, 0)
		if err != nil || parent <= 1 || errno != 0 || os.Getppid() != parent {
			os.Exit(1)
		}
	case "guard":
		// The native subreaper must survive supervisor loss to drain descendants.
	default:
		os.Exit(2)
	}
	cli.Main()
}
