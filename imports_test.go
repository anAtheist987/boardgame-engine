package engine_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Include test fixtures, command packages and inactive build constraints.
func ported(path string) bool {
	for _, dir := range []string{"internal/tools/canongen/", "toolkit/im/", "provider/", "gate/", "gametest/", "kernel/wire/canon", "toolkit/draft/oracle_", "bgecmd/gate"} {
		if strings.HasPrefix(path, dir) {
			return true
		}
	}
	return false
}

func TestPortImports(t *testing.T) {
	mod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	module := strings.Fields(string(mod))[1]
	err = filepath.WalkDir(".", func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		path := filepath.ToSlash(file)
		if d.IsDir() || !ported(path) || !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			rel, ok := strings.CutPrefix(p, module+"/")
			if !ok {
				if strings.Contains(strings.Split(p, "/")[0], ".") || strings.HasPrefix(p, "bge/") {
					t.Errorf("%s imports external package %s", path, p)
				}
				continue
			}
			dir := filepath.ToSlash(filepath.Dir(path))
			switch {
			case strings.HasPrefix(dir, "gametest"):
				if strings.HasPrefix(rel, "gametest") || rel == "wire" || rel == "game" {
					continue
				}
				// The in-memory host, real-host parity fixtures and tagged
				// evidence hooks still need these specific implementation APIs.
				switch rel {
				case "kernel", "kernel/exec", "examples/demo", "unstable/host", "unstable/storage", "unstable/table", "unstable/transport":
					if dir == "gametest/white" {
						t.Errorf("%s leaks host dependency %s", path, p)
					}
				default:
					t.Errorf("%s imports unexpected package %s", path, p)
				}
			case strings.HasPrefix(dir, "gate/run"):
				if !strings.HasPrefix(rel, "gate/run") {
					t.Errorf("%s imports outside runner: %s", path, p)
				}
			case strings.HasPrefix(dir, "gate/judge"):
				if rel != "gate/judge" && rel != "game" && rel != "kernel" && rel != "wire" {
					t.Errorf("%s imports outside reader: %s", path, p)
				}
			case dir == "gate" || dir == "gate/testgame":
				if rel != "plugin" && rel != "game" && rel != "wire" && !strings.HasPrefix(rel, "toolkit/") {
					t.Errorf("%s imports outside author API: %s", path, p)
				}
			case dir == "toolkit/im" && !strings.HasSuffix(path, "_test.go"), strings.HasPrefix(dir, "internal/tools/canongen") && dir != "internal/tools/canongen/testdata":
				t.Errorf("%s must use only the standard library, found %s", path, p)
			case dir == "provider/proto", dir == "provider/serve", dir == "provider/examples", strings.HasPrefix(dir, "provider/cmd/"):
				if rel != "game" && rel != "wire" && rel != "examples/demo" && rel != "provider/proto" && rel != "provider/serve" && rel != "provider/examples" {
					t.Errorf("%s imports non-SDK package %s", path, p)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
