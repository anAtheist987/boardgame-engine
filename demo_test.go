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

func engineModule(t *testing.T) string {
	t.Helper()
	mod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(mod))[1]
}

func publicImport(module, path string, external bool) bool {
	if rel, ok := strings.CutPrefix(path, module+"/"); ok {
		switch rel {
		case "game", "wire", "plugin", "seat", "host", "lookup":
			return true
		}
		return strings.HasPrefix(rel, "toolkit/") || external && rel == "bgecmd"
	}
	if external && strings.HasPrefix(path, "example.org/ext/") {
		return true
	}
	return !strings.Contains(strings.Split(path, "/")[0], ".") && !strings.HasPrefix(path, "bge/")
}

// Parse imports even in tests, platform-specific files and tagged sources.
func checkClients(t *testing.T, dir string, external bool) {
	t.Helper()
	module := engineModule(t)
	files := 0
	err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(file, ".go") {
			return nil
		}
		files++
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			if !publicImport(module, p, external) {
				t.Errorf("%s imports %s", file, p)
			}
		}
		return nil
	})
	if err != nil || files == 0 {
		t.Fatal("client sources", dir, files, err)
	}
}

func TestDemoImports(t *testing.T) {
	checkClients(t, "examples", false)
	module := engineModule(t)
	for _, p := range []string{"kernel", "kernel/wire", "kernel/exec", "unstable/host", "unstable/storage", "internal/x"} {
		for _, external := range []bool{false, true} {
			if publicImport(module, module+"/"+p, external) {
				t.Fatal("allowed", p)
			}
		}
	}
}

func TestExternalImports(t *testing.T) {
	const dir = "../tools/corev1/extmod"
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		if _, err := os.Stat("../go.work"); os.IsNotExist(err) {
			t.Skip("standalone engine distribution")
		}
	}
	checkClients(t, dir, true)
}
