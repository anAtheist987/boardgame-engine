package exec_test

import (
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Inspect production files even under inactive build constraints. Callers
// pass each state, reducer and game-owned helper directory in the path list.
func stateImports(name string, src any) error {
	f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
	if err != nil {
		return err
	}
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return err
		}
		if path == "unsafe" || path == "reflect" {
			return fmt.Errorf("%s imports %s", name, path)
		}
	}
	return nil
}

func TestStateImports(t *testing.T) {
	for _, bad := range []string{`r "reflect"`, `_ "unsafe"`, `. "ref\x6cect"`} {
		if stateImports("negative.go", "package state; import "+bad) == nil {
			t.Fatal("accepted", bad)
		}
	}
	dirs := append([]string{"../../examples/demo"}, filepath.SplitList(os.Getenv("P2_STATE_DIRS"))...)
	for _, dir := range dirs {
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
				continue
			}
			if err := stateImports(filepath.Join(dir, f.Name()), nil); err != nil {
				t.Error(err)
			}
			checked++
		}
		if checked == 0 {
			t.Fatal("empty package", dir)
		}
		t.Log(dir, checked)
	}
}
