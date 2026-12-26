// Command bge is the standalone engine with its conformance example.
package main

import (
	"bge.invalid/engine/bgecmd"
	"bge.invalid/engine/examples/demo"
)

func main() { bgecmd.Main(demo.Game()) }
