// Command demo-provider is the stdio child used by provider conformance tests.
package main

import (
	"os"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/provider/examples"
	"bge.invalid/engine/provider/serve"
)

func main() {
	f := demo.Factory()
	info := serve.Info{Version: 1, Versions: f.Versions, Privacy: f.Privacy}
	if serve.Serve[string](examples.Demo{}, info, os.Stdin, os.Stdout) != nil {
		os.Exit(1)
	}
}
