//go:build bge_test

package bench

import (
	"os"
	"path/filepath"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/exec"
)

func registry() []exec.Factory { return []exec.Factory{demo.Factory()} }
func TestMain(m *testing.M) {
	if len(os.Args) == 4 {
		switch os.Args[1] {
		case "cold", "cli", "persistent", "warm-cli":
			Main(registry, nil)
			return
		}
	}
	os.Exit(m.Run())
}

func TestPairedHosts(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "input")
	prepare(dir, registry, Recipe{Play: Demo}, 0, false)
	before := inspect(dir)
	exe, e := os.Executable()
	check(e)
	a := Series{Fixture: dir, Out: filepath.Join(root, "output"), Subjects: [2]Subject{{exe, "self"}, {exe, "self"}}, N: 1, Absent: 1}
	a.Run()
	if after := inspect(dir); after != before {
		t.Fatal("mutated fixture")
	}
	results, e := filepath.Glob(filepath.Join(a.Out, "*.csv"))
	check(e)
	if len(results) != 16 {
		t.Fatal("missing cells")
	}
	a.Resume = true
	a.Run()
	a.Subjects[1].Pin = "drift"
	mustFail(t, a.Run)
}
