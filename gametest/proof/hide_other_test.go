//go:build !windows

package proof

import "os/exec"

func hide(c *exec.Cmd) {}
