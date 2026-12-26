// Test-only overlay. Golden scenarios construct partial rules positions,
// bypassing the installed provider. Capture their actual event traces,
// including forked rejection probes, without changing the oracle.
package rules

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/game"
	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/wire"
	"bge.invalid/games/imperium/model"
)

type traceP2 struct {
	initial model.State
	events  []Event
	states  []model.State
}

var tracesP2 map[*scenarioTx]*traceP2

func captureP2(tx *scenarioTx, e *Event, next model.State) {
	if tracesP2 == nil {
		return
	}
	tr := tracesP2[tx]
	if tr == nil {
		tr = &traceP2{initial: tx.s}
		tracesP2[tx] = tr
	}
	if e != nil {
		tr.events = append(tr.events, *e)
		tr.states = append(tr.states, next)
	}
}

type goldenP2 struct {
	game.Provider[model.State]
	trace *traceP2
	index int
}

func (g *goldenP2) Encode(s model.State) ([]byte, error) { return wire.Canonical(s) }
func (g *goldenP2) Decode(b []byte) (model.State, error) {
	var s model.State
	err := json.Unmarshal(b, &s)
	return s, err
}
func makeP2(k string, v any) exec.Fact {
	b, err := wire.Canonical(v)
	if err != nil {
		panic(err)
	}
	return exec.Fact{Kind: k, Ver: 1, RuleRef: wire.Refs{"T:rules#1"}, Body: b}
}
func (g *goldenP2) Setup(tx *game.Tx[model.State], _ wire.Config) error {
	return tx.Emit(makeP2("start", g.trace.initial))
}
func (g *goldenP2) Apply(tx *game.Tx[model.State], _, _ string, _ wire.Action) error {
	_ = tx.Read()
	return tx.Emit(makeP2("step", g.trace.events[g.index]))
}
func (g *goldenP2) Reduce(s model.State, f game.Fact) (model.State, error) {
	if f.Kind == "start" {
		return g.Decode(f.Body)
	}
	var e Event
	if err := json.Unmarshal(f.Body, &e); err != nil {
		return s, err
	}
	return Reduce(s, e)
}
func (g *goldenP2) Status(model.State, string) (exec.Status, error) {
	return exec.Status{Where: []string{"trace"}}, nil
}
func (g *goldenP2) Observe(s model.State, _ string) (wire.View, error) { return wire.View{}, nil }
func (g *goldenP2) Decisions(model.State, string) ([]exec.Decision, error) {
	return []exec.Decision{{Join: "ordered", Key: "event", Context: "trace", Tags: []string{"forced"}, RuleRef: wire.Refs{"T:rules#1"}}}, nil
}
func runP2Trace(t *testing.T, tr *traceP2, id string) {
	t.Helper()
	g := &goldenP2{trace: tr}
	pins := demo.Factory().Versions
	pins.Game = "TRACE"
	f := game.Bind[model.State](g, pins, "certified")
	cfg := wire.Config{Scenario: "case", Seats: []string{"A"}}
	a, err := f.Open("m", cfg, [32]byte{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.Isolated().Open("m", cfg, [32]byte{})
	if err != nil {
		t.Fatal(err)
	}
	q := wire.Request{V: 1, Match: "m", Seat: "A", Cmd: "new", Game: pins.Game, Config: &cfg}
	encode := func(v any) []byte {
		x, err := wire.Canonical(v)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	for i := range len(tr.events) + 1 {
		g.index = i - 1
		q.CommandID = fmt.Sprintf("case_%016d", i)
		x, y := a.Prepare(q, nil), b.Prepare(q, nil)
		if !x.Result.OK || !bytes.Equal(encode(x.Result), encode(y.Result)) || !bytes.Equal(encode(x.Step), encode(y.Step)) || x.Publish() != nil || y.Publish() != nil {
			t.Fatalf("%s event %d %+v", id, i, x.Result.Reject)
		}
		left, e1 := a.Checkpoint()
		right, e2 := b.Checkpoint()
		if e1 != nil || e2 != nil || !bytes.Equal(left, right) {
			t.Fatal("checkpoint", id, i)
		}
		var cp struct {
			Head struct{ State json.RawMessage }
		}
		if err := json.Unmarshal(left, &cp); err != nil {
			t.Fatal(err)
		}
		expected := tr.initial
		if i != 0 {
			expected = tr.states[i-1]
		}
		raw, err := json.Marshal(expected)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := wire.CanonicalJSON(raw)
		if err != nil || !bytes.Equal(ref, cp.Head.State) {
			t.Fatalf("%s event %d state mismatch", id, i)
		}
		v := a.Prepare(wire.Request{V: 1, Match: "m", Seat: "A", Cmd: "view"}, nil).Result.Data.(wire.ViewData)
		q = wire.Request{V: 1, Match: "m", Seat: "A", Cmd: "commit", Basis: kernel.Basis(v.View.Prompts[0]), Action: &wire.Action{Kind: "event", Path: wire.Path{{Name: "kind", IDs: []string{"event"}}}}}
	}
}
func TestP2Goldens(t *testing.T) {
	cases, _ := loadAllScenarios(t)
	results := map[string]int{}
	total, events := 0, 0
	for _, sc := range cases {
		tracesP2 = make(map[*scenarioTx]*traceP2)
		result := runScenario(sc)
		results[result.status]++
		if len(tracesP2) == 0 {
			t.Fatalf("no golden capture %s", sc.ID)
		}
		for _, tr := range tracesP2 {
			runP2Trace(t, tr, sc.ID)
			total++
			events += len(tr.events)
		}
		tracesP2 = nil
	}
	t.Logf("matched %d cases %d traces %d transitions, oracle %v", len(cases), total, events, results)
}
