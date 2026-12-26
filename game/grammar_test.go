package game_test

import (
	"bytes"
	"fmt"
	"reflect"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/game"
	"bge.invalid/engine/toolkit/actiontree"
	"bge.invalid/engine/wire"
)

func branch(name, kind string, ids ...string) *actiontree.Branch {
	b := &actiontree.Branch{Slot: wire.Slot{Name: name, Kind: kind, RuleRef: wire.Refs{"TEST:rules#1"}}}
	for _, id := range ids {
		b.Choices = append(b.Choices, actiontree.Choice{ID: id, Label: id})
	}
	return b
}

func action(k string, tail ...wire.Step) wire.Action {
	return wire.Action{Kind: k, Path: append(wire.Path{{Name: "kind", IDs: []string{k}}}, tail...)}
}

func TestGrammar(t *testing.T) {
	g := game.Grammar[state]{Order: "v1", Next: func(s state, seat, key string, p wire.Path) (*actiontree.Branch, *wire.Reject) {
		if key != "pick" {
			t.Fatal("lost decision key")
		}
		if len(p) == 0 {
			switch s.Version {
			case 1:
				return branch("kind", "enum", "flat", "pass"), nil
			case 2:
				return branch("kind", "enum", "range"), nil
			case 3:
				b := branch("kind", "enum")
				b.Count = 65
				b.At = func(i int) actiontree.Choice { return actiontree.Choice{ID: fmt.Sprintf("opt%02d", i)} }
				return b, nil
			case 4, 5:
				return branch("kind", "enum", "broken"), nil
			}
		}
		switch p[0].IDs[0] {
		case "flat":
			if len(p) == 1 {
				return branch("target", "entity", "x", "y"), nil
			}
		case "range":
			lo, hi, step := int64(1), int64(5), int64(2)
			switch len(p) {
			case 1:
				b := branch("count", "int")
				b.Slot.Min, b.Slot.Max, b.Slot.Step = &lo, &hi, &step
				return b, nil
			case 2:
				b := branch("team", "subset", "z", "a", "b")
				hi = 2
				b.Slot.Min, b.Slot.Max = &lo, &hi
				return b, nil
			case 3:
				if *p[1].Number == 1 && len(p[2].IDs) > 1 {
					return nil, &wire.Reject{Code: "TOO_MANY", RuleRef: wire.Refs{"TEST:rules#2"}}
				}
			}
		case "broken":
			if s.Version == 4 {
				return branch("more", "space"), nil
			}
			return nil, &wire.Reject{Code: "BAD_OPTION", RuleRef: wire.Refs{"TEST:rules#2"}}
		}
		return nil, nil
	}}
	x := spec()
	x.Grammar = &g
	if _, err := game.Define(x); err == nil {
		t.Fatal("Expand and Grammar")
	}
	x.Expand = nil
	p := mustDefine(t, x)
	valid := g
	g.Next = nil
	if _, err := game.Define(x); err == nil {
		t.Fatal("nil Next")
	}
	expand := func(version int, path wire.Path, cursor *string) wire.ActionNode {
		t.Helper()
		n, err := p.Expand(state{Version: version}, "A", "pick", "p1@1", path, cursor)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	root := expand(1, nil, nil)
	if root.Completeness != "exact" || *root.Total != 3 || len(root.Options) != 3 || len(root.Options[0].Path) != 2 {
		t.Fatal("flatten", root)
	}
	for _, o := range root.Options {
		a := wire.Action{Kind: o.Path[0].IDs[0], Path: o.Path}
		if !o.Leaf || valid.Validate(state{Version: 1}, "A", "pick", a) != nil {
			t.Fatal("bad leaf")
		}
		if _, err := p.Expand(state{Version: 1}, "A", "pick", "p1@1", a.Path, nil); !reflect.DeepEqual(err, game.Reject("ACTION_COMPLETE", "", root.Slot.RuleRef)) {
			t.Fatal(err)
		}
	}
	r := action("range")
	if expand(2, nil, nil).Options[0].Leaf || expand(2, r.Path, nil).Completeness != "ranged" {
		t.Fatal("range")
	}
	one, two, three := int64(1), int64(2), int64(3)
	count := wire.Step{Name: "count", Number: &three}
	team := wire.Step{Name: "team", IDs: []string{"z", "a"}}
	subset := expand(2, action("range", count).Path, nil)
	if subset.Completeness != "ranged" || len(subset.Options) != 3 || subset.Options[0].Leaf {
		t.Fatal(subset)
	}
	check := func(a wire.Action) error { return valid.Validate(state{Version: 2}, "A", "pick", a) }
	if err := check(action("range", count, team)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []wire.Action{r, action("range", wire.Step{Name: "count", Number: &two}, team), action("range", count), action("range", count, wire.Step{Name: "team", IDs: []string{"a", "z"}}), action("range", count, wire.Step{Name: "team", IDs: []string{"z", "z"}})} {
		if check(bad) == nil {
			t.Fatal("invalid path", bad)
		}
	}
	if !reflect.DeepEqual(check(action("range", wire.Step{Name: "count", Number: &one}, team)), game.Reject("TOO_MANY", "", wire.Refs{"TEST:rules#2"})) {
		t.Fatal("constraint")
	}
	page := expand(3, nil, nil)
	if page.Cursor == nil {
		t.Fatal("missing cursor")
	}
	for _, wrong := range []struct {
		seat, basis string
		path        wire.Path
	}{{"B", "p1@1", nil}, {"A", "p1@2", nil}, {"A", "p1@1", r.Path}} {
		if _, err := p.Expand(state{Version: 3}, wrong.seat, "pick", wrong.basis, wrong.path, page.Cursor); !reflect.DeepEqual(err, game.Reject("BAD_CURSOR", "", wire.Refs{"BGE:wire#cursor"})) {
			t.Fatal("unbound cursor", err)
		}
	}
	seen := 0
	for {
		if page.Completeness != "paged" || *page.Total != 65 {
			t.Fatal("page count")
		}
		for _, o := range page.Options {
			if !o.Leaf || o.ID != fmt.Sprintf("opt%02d", seen) || valid.Validate(state{Version: 3}, "A", "pick", action(o.ID)) != nil {
				t.Fatal(seen)
			}
			seen++
		}
		if page.Cursor == nil {
			break
		}
		a, _ := wire.Canonical(expand(3, nil, page.Cursor))
		page = expand(3, nil, page.Cursor)
		b, _ := wire.Canonical(page)
		if !bytes.Equal(a, b) {
			t.Fatal("unstable page")
		}
	}
	if seen != 65 {
		t.Fatal(seen)
	}
	for _, v := range []int{4, 5} {
		if _, err := p.Expand(state{Version: v}, "A", "pick", "p1@1", nil, nil); err == nil || err.Error() == "rule rejection" {
			t.Fatal("dangling option did not fault", v)
		}
	}
}

func TestGrammarChecksBeforeAct(t *testing.T) {
	x := spec()
	k := game.FactKind[state, struct{}]{Kind: "genesis", Ver: 1, Envelope: func(state, struct{}) (wire.Refs, []string) { return wire.Refs{"TEST:rules#1"}, nil }, Reduce: func(state, struct{}) (state, error) { return state{1, []int{1}}, nil }}
	x.Setup = func(tx *game.Tx[state], _ wire.Config) error { return k.Emit(tx, struct{}{}) }
	x.Reduce = game.Facts[state](k)
	x.Expand = nil
	x.Grammar = &game.Grammar[state]{Next: func(s state, seat, key string, p wire.Path) (*actiontree.Branch, *wire.Reject) {
		if len(p) == 0 {
			return branch("kind", "enum", "play"), nil
		}
		return nil, nil
	}}
	calls := 0
	x.Apply = func(tx *game.Tx[state], seat, key string, a wire.Action) error {
		calls++
		return tx.Boundary(wire.Stop{Reason: "hidden", RuleRef: wire.Refs{"TEST:rules#1"}})
	}
	cfg := wire.Config{Scenario: "single", Seats: []string{"A"}}
	e, err := game.Bind(mustDefine(t, x), demo.Factory().Versions, "uncertified").Open("test", cfg, [32]byte{})
	if err != nil {
		t.Fatal(err)
	}
	start := e.Prepare(wire.Request{V: 1, Cmd: "new", Match: "test", Seat: "A", Game: "DEMO", Config: &cfg, CommandID: "grammar_test_0001"}, nil)
	if !start.Result.OK || start.Publish() != nil {
		t.Fatal(start.Result.Reject)
	}
	preview := func(basis string, a wire.Action) wire.Response {
		return e.Prepare(wire.Request{V: 1, Cmd: "preview", Match: "test", Seat: "A", Action: &a, Basis: basis}, nil).Result
	}
	if r := preview("p1@2", action("play")); r.OK || calls != 0 {
		t.Fatal("guessed basis")
	}
	if r := preview("p1@1", action("invalid")); r.OK || r.Reject.Code != "ILLEGAL_PATH" || r.Reject.RuleRef[0] != "TEST:rules#1" || calls != 0 {
		t.Fatal("invalid verb reached Apply", r)
	}
	if r := preview("p1@1", action("play")); !r.OK || calls != 1 || r.Data.(wire.PreviewData).Stop.Reason != "hidden" {
		t.Fatal("hidden boundary lost", r)
	}
}
