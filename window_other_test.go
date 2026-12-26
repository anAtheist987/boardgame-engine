//go:build !windows

package engine_test

import "os/exec"

func hide(*exec.Cmd) {}
