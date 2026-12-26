package main

import (
	"os"

	"bge.invalid/engine/gate/remote"
)

func main() {
	os.Exit(remote.RunCLI(os.Args[1:], os.Stdout, os.Stderr))
}
