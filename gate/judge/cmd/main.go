// Command gatejudge is a standalone, title-free reader.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"bge.invalid/engine/gate/judge"
)

func main() {
	var t judge.Trust
	flag.StringVar(&t.Binary, "binary", "", "reviewed executable SHA-256")
	flag.StringVar(&t.Plan, "plan", "", "reviewed plan SHA-256")
	flag.StringVar(&t.Tags, "tags", "", "exact producer build tags")
	flag.Parse()
	if flag.NArg() != 1 || t.Plan == "" || t.Binary == "" {
		flag.Usage()
		os.Exit(2)
	}
	v, err := judge.Verify(flag.Arg(0), t)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	json.NewEncoder(os.Stdout).Encode(v)
	if v.Status != "pass" {
		os.Exit(1)
	}
}
