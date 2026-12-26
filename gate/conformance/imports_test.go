package conformance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStateImports(t *testing.T) {
	root := t.TempDir()
	write := func(file, src string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "state_test.go"), "package state; import \"reflect\"")
	if StateImports(root) == nil || StateImports("") == nil {
		t.Fatal("credited missing or test-only source")
	}
	file := filepath.Join(root, "state.go")
	write(file, "package state; import reflect \"fmt\"")
	if StateImports(file) == nil {
		t.Fatal("accepted a file as a root")
	}
	if err := StateImports(root); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "reduce")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(sub, "reduce_plan9.go")
	for _, bad := range []string{`r "reflect"`, `_ "unsafe"`, `. "ref\x6cect"`, "(\"fmt\"; `unsafe`)"} {
		write(file, "//go:build never\n\npackage reduce; import "+bad)
		if err := StateImports(root); err == nil || !strings.Contains(err.Error(), " imports ") {
			t.Fatal("missed forbidden import", bad, err)
		}
	}
	write(file, "package reduce; import (")
	if StateImports(root) == nil {
		t.Fatal("accepted malformed imports")
	}
}
