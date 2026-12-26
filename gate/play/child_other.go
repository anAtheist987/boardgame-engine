//go:build !windows

package play

import "os/exec"

func Hidden(*exec.Cmd) {}
