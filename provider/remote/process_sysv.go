//go:build aix || solaris

package remote

import (
	"os/exec"
	"syscall"
)

// No Getpgid in these syscall packages. Fail before exec, allowing
// Cmd.Start to close its pipes. A procfs entry cannot prove ownership.
func groupWitness(cmd *exec.Cmd) (func(int) bool, func()) {
	cmd.Err = syscall.ENOSYS
	return nil, nil
}
