package engine_test

import (
	"bytes"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestSeatDependencies(t *testing.T) {
	mod := engineModule(t)
	for _, tags := range []string{"", "bge_test"} {
		cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "-tags="+tags, "./seat")
		cmd.Env = append(os.Environ(), "GOWORK=off")
		hide(cmd)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list: %v %s", err, output)
		}
		for _, path := range strings.Fields(string(output)) {
			if p, ok := strings.CutPrefix(path, mod+"/"); ok {
				switch p {
				case "seat", "wire", "kernel/wire", "unstable/transport", "internal/transport":
				default:
					t.Errorf("seat imports %s (%s)", path, tags)
				}
			}
		}
	}
}

// Use the active toolchain's actual export data, with no workspace or root
// shims. Check both normal and gate builds. A gate hook must never be added to
// a facade, even conditionally.
func facadeImporter(t *testing.T, tags string) types.Importer {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "-export", "-tags="+tags,
		"-f", "{{.ImportPath}} {{.Export}}", "./host", "./lookup", "./seat", "./wire")
	cmd.Env = append(os.Environ(), "GOWORK=off")
	hide(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v %s", err, stderr.Bytes())
	}
	archives := map[string]string{}
	for _, row := range strings.Split(string(out), "\n") {
		path, archive, _ := strings.Cut(row, " ")
		archives[path] = archive
	}
	return importer.ForCompiler(token.NewFileSet(), "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(archives[path])
	})
}

// Inspect callable methods, including promotions through private embeddings,
// and all public data. Ordinary private fields are implementation details.
func forbidden(pkg, wire *types.Package, module string) []string {
	allowed := map[string]bool{
		"context": true, "time": true,
		module + "/seat": true, module + "/host": true, module + "/lookup": true,
		module + "/seat/launcher": true, module + "/plugin": true, module + "/wire": true,
	}
	seen := map[types.Type]bool{}
	var bad []string
	checkCall := func(o types.Object) {
		if o.Pkg() != pkg {
			return
		}
		if sig, ok := o.Type().(*types.Signature); ok {
			for _, tuple := range []*types.Tuple{sig.Params(), sig.Results()} {
				for i := 0; i < tuple.Len(); i++ {
					if types.Identical(tuple.At(i).Type(), types.Universe.Lookup("any").Type()) {
						bad = append(bad, o.Name()+" uses any")
					}
				}
			}
		}
	}
	var walk func(types.Type)
	checkName := func(n *types.TypeName) {
		if n.Pkg() == nil {
			return
		}
		path := n.Pkg().Path()
		// Until the split shims retire, only exact public wire aliases
		// may have an underlying name in kernel/wire.
		if path == module+"/kernel/wire" {
			w := wire.Scope().Lookup(n.Name())
			if w != nil && w.Exported() && types.Identical(w.Type(), n.Type()) {
				return
			}
		}
		if !allowed[path] || !n.Exported() {
			bad = append(bad, path+"."+n.Name())
		}
	}
	args := func(ts *types.TypeList) {
		for i := 0; i < ts.Len(); i++ {
			walk(ts.At(i))
		}
	}
	params := func(ps *types.TypeParamList) {
		for i := 0; i < ps.Len(); i++ {
			walk(ps.At(i).Constraint())
		}
	}
	walk = func(t types.Type) {
		if t == nil || seen[t] {
			return
		}
		seen[t] = true
		switch v := t.(type) {
		case *types.Basic:
		case *types.Alias:
			checkName(v.Obj())
			args(v.TypeArgs())
			params(v.TypeParams())
			walk(v.Rhs())
		case *types.Named:
			checkName(v.Obj())
			args(v.TypeArgs())
			params(v.TypeParams())
			walk(v.Underlying())
			methods := types.NewMethodSet(types.NewPointer(v))
			for i := 0; i < methods.Len(); i++ {
				if m := methods.At(i).Obj(); m.Exported() {
					checkCall(m)
					walk(m.Type())
				}
			}
		case *types.Struct:
			for i := 0; i < v.NumFields(); i++ {
				if f := v.Field(i); f.Exported() {
					walk(f.Type())
				}
			}
		case *types.Interface:
			for i := 0; i < v.NumMethods(); i++ {
				walk(v.Method(i).Type())
			}
			for i := 0; i < v.NumEmbeddeds(); i++ {
				walk(v.EmbeddedType(i))
			}
		case *types.Signature:
			params(v.TypeParams())
			params(v.RecvTypeParams())
			if v.Params() != nil {
				walk(v.Params())
			}
			if v.Results() != nil {
				walk(v.Results())
			}
		case *types.Tuple:
			for i := 0; i < v.Len(); i++ {
				walk(v.At(i).Type())
			}
		case *types.Map:
			walk(v.Key())
			walk(v.Elem())
		case *types.Pointer:
			walk(v.Elem())
		case *types.Array:
			walk(v.Elem())
		case *types.Slice:
			walk(v.Elem())
		case *types.Chan:
			walk(v.Elem())
		case *types.TypeParam:
			walk(v.Constraint())
		case *types.Union:
			for i := 0; i < v.Len(); i++ {
				walk(v.Term(i).Type())
			}
		default:
			bad = append(bad, "unhandled "+t.String())
		}
	}
	for _, name := range pkg.Scope().Names() {
		if o := pkg.Scope().Lookup(name); o.Exported() {
			checkCall(o)
			walk(o.Type())
		}
	}
	return bad
}

func TestFacadeSurface(t *testing.T) {
	mod := engineModule(t)
	for _, tags := range []string{"", "bge_test"} {
		imp := facadeImporter(t, tags)
		load := func(name string) *types.Package {
			p, err := imp.Import(mod + "/" + name)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
		wire := load("wire")
		for _, name := range []string{"host", "lookup", "seat"} {
			if bad := forbidden(load(name), wire, mod); len(bad) > 0 {
				t.Errorf("%s %s exposes %v", tags, name, bad)
			}
		}
		op := load("host").Scope().Lookup("Operator").Type()
		conn := load("seat").Scope().Lookup("Conn").Type()
		for _, pair := range [][2]types.Type{{op, conn}, {conn, op}} {
			a, b := pair[0], pair[1]
			if types.ConvertibleTo(a, b) || types.ConvertibleTo(types.NewPointer(a), types.NewPointer(b)) {
				t.Fatal("operator and seat are convertible")
			}
		}
		// Plant leaks in an in-memory package. The plugin loader control
		// traverses a public field and callback into the old exec.Factory.
		for _, src := range []string{
			"func Bad(x any) {}",
			"import p \"MODULE/unstable/host\"; type Server = p.Server",
			"import p \"MODULE/unstable/storage\"; type X struct{}; func (*X) Leak() map[string][]*p.Store { panic(0) }",
			"import p \"MODULE/plugin\"; type Config struct{ Games []p.Game }",
			"import p \"MODULE/kernel/exec\"; type Leak interface { Bad(func([]p.Step)) }",
		} {
			fs := token.NewFileSet()
			f, err := parser.ParseFile(fs, "leak.go", "package host\n"+strings.ReplaceAll(src, "MODULE", mod), 0)
			if err != nil {
				t.Fatal(err)
			}
			cfg := types.Config{Importer: imp}
			p, err := cfg.Check(mod+"/host", fs, []*ast.File{f}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if bad := forbidden(p, wire, mod); len(bad) == 0 {
				t.Fatal("missed leak", src)
			}
		}
	}
}
