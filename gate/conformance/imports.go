package conformance

import (
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// StateImports checks all production Go files below a caller-supplied state
// and reducer source root, including helpers and inactive build constraints.
// It does not follow links or infer package coverage from the current build.
func StateImports(root string) error {
	checked := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root && !d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("expected source directory without links: %s", path)
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("non-regular source: %s", path)
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			name, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			if name == "unsafe" || name == "reflect" {
				return fmt.Errorf("%s imports %s", path, name)
			}
		}
		checked++
		return nil
	})
	if err == nil && checked == 0 {
		return errors.New("no production Go files")
	}
	return err
}
