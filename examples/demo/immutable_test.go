package demo

import (
	"crypto/sha256"
	"flag"
	"fmt"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/toolkit/im"
	"bge.invalid/engine/wire"
)

type demoWitness struct {
	game.Provider[state]
	held []func() bool
}

func (g *demoWitness) save(v any) {
	before := fmt.Sprintf("%#v", v)
	g.held = append(g.held, func() bool { return before == fmt.Sprintf("%#v", v) })
}
func (g *demoWitness) Encode(s state) ([]byte, error) {
	g.save(s)
	b, err := g.Provider.Encode(s)
	g.save(b)
	return b, err
}
func (g *demoWitness) Decode(b []byte) (state, error) {
	g.save(b)
	s, err := g.Provider.Decode(b)
	g.save(s)
	return s, err
}
func (g *demoWitness) Setup(tx *game.Tx[state], c wire.Config) error {
	g.save(c)
	return g.Provider.Setup(tx, c)
}
func (g *demoWitness) Apply(tx *game.Tx[state], seat, key string, a wire.Action) error {
	g.save(a)
	g.save(tx.Read())
	return g.Provider.Apply(tx, seat, key, a)
}
func (g *demoWitness) Reduce(s state, f game.Fact) (state, error) {
	g.save(s)
	g.save(f)
	next, err := g.Provider.Reduce(s, f)
	g.save(next)
	return next, err
}
func (g *demoWitness) Decisions(s state, seat string) ([]game.Decision, error) {
	g.save(s)
	ds, err := g.Provider.Decisions(s, seat)
	g.save(ds)
	return ds, err
}
func (g *demoWitness) Observe(s state, seat string) (wire.View, error) {
	g.save(s)
	v, err := g.Provider.Observe(s, seat)
	g.save(v)
	return v, err
}
func (g *demoWitness) Status(s state, seat string) (game.Status, error) {
	g.save(s)
	v, err := g.Provider.Status(s, seat)
	g.save(v)
	return v, err
}
func (g *demoWitness) Expand(s state, seat, key, basis string, path wire.Path, cursor *string) (wire.ActionNode, error) {
	g.save(s)
	g.save(path)
	n, err := g.Provider.Expand(s, seat, key, basis, path, cursor)
	g.save(n)
	return n, err
}
func (g *demoWitness) Redact(f game.Fact, seat string) (*wire.VisibleEvent, error) {
	g.save(f)
	v, err := g.Provider.Redact(f, seat)
	g.save(v)
	return v, err
}
func (g *demoWitness) Allow(ns, kind string, f wire.Fields) bool {
	g.save(f)
	return g.Provider.Allow(ns, kind, f)
}

var demoSamples = flag.Int("p2.demo", 4, "DEMO games with retained provider values per mode")

func TestDemoImmutable(t *testing.T) {
	if err := im.ProofOf[state](); err != nil {
		t.Fatal(err)
	}
	// Use the public vectors so the example depends only on author APIs.
	request, _ := publicVectors(t)
	create := request("new")
	for _, isolated := range []bool{false, true} {
		for n := range *demoSamples {
			g := &demoWitness{Provider: declared()}
			f := game.Bind[state](g, Factory().Versions, "certified")
			if isolated {
				f = f.Isolated()
			}
			seed := sha256.Sum256([]byte(fmt.Sprintf("gate-v1/%d", n)))
			e, err := f.Open(create.Match, *create.Config, seed)
			if err != nil {
				t.Fatal(err)
			}
			for _, cmd := range []string{"new", "view", "expand", "preview", "commit", "view"} {
				r := request(cmd)
				o := e.Prepare(r, nil)
				if !o.Result.OK || (r.IsWrite() && (o.Publish == nil || o.Publish() != nil)) {
					t.Fatalf("seed %d %s: %v", n, cmd, o.Result.Reject)
				}
			}
			if len(g.held) == 0 {
				t.Fatal("no retained values")
			}
			for _, ok := range g.held {
				if !ok() {
					t.Fatalf("seed %d retained value drift", n)
				}
			}
		}
	}
}
