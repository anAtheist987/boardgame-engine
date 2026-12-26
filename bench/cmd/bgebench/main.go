package main

import (
	"bge.invalid/engine/bench"
	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/exec"
)

func main() {
	bench.Main(func() []exec.Factory { return []exec.Factory{demo.Factory()} }, bench.Registry{"demo": {Play: bench.Demo}})
}
