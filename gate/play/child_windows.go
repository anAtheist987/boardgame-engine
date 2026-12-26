package play

import (
	"os/exec"
	"syscall"
)

// Hidden runs a child without opening a new console.
func Hidden(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} }
