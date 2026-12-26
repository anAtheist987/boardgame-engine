//go:build unix

package launcher

import (
	"os"
	"os/exec"
)

func privateDir(root string) (string, error) {
	return os.MkdirTemp(root, "bge-harness-")
}

func platformSetup(*exec.Cmd) {}
