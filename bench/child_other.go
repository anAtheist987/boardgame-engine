//go:build !windows

package bench

import "os/exec"

func hide(*exec.Cmd) {}
