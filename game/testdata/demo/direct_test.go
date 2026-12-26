// See private.json. Substitute an absolute path to the old checkout for BASE.
// These calls include malformed inputs that cannot reach rules via wire v1.
package demo

import (
	"bytes"
	"reflect"
	"testing"

	demo "bge.invalid/engine/examples/demo/testdata/original"
	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

func mustFact(kind string) game.Fact {
	f, err := fact(kind)
	if err != nil {
		panic(err)
	}
	return f
}

func TestDirectFacts(t *testing.T) {
	ref := demo.Original{}
	p, err := rules()
	requireOK(t, err)
	var s state
	for _, kind := range []string{"genesis", "ended"} {
		f := mustFact(kind)
		next, e := ref.Reduce(demo.Position(s.Position), f)
		got, g := p.Reduce(s, f)
		requireOK(t, e)
		requireOK(t, g)
		if got.Position != string(next) {
			t.Fatal("fact produced different positions")
		}
		for _, seat := range []string{"A", "B"} {
			a, e := ref.Redact(f, seat)
			b, g := p.Redact(f, seat)
			requireOK(t, e)
			requireOK(t, g)
			same(t, b, a)
		}
		for _, mutate := range []func(*game.Fact){
			func(f *game.Fact) { f.Kind = "unknown" },
			func(f *game.Fact) { f.Ver = 0 },
			func(f *game.Fact) { f.Ver++ },
			func(f *game.Fact) { f.RuleRef = nil },
			func(f *game.Fact) { f.RuleRef = wire.Refs{"DEMO:rules#2"} },
			func(f *game.Fact) { f.RuleRef = append(f.RuleRef, rule) },
			func(f *game.Fact) { f.Audience = nil },
			func(f *game.Fact) { f.Audience = append(f.Audience, "A") },
			func(f *game.Fact) { f.Audience = []string{"B"} },
			func(f *game.Fact) { f.Body = nil },
			func(f *game.Fact) { f.Body = []byte("null") },
			func(f *game.Fact) { f.Body = []byte("{") },
			func(f *game.Fact) { f.Body = []byte(`{"extra":1}`) },
			func(f *game.Fact) { f.Body = []byte("{}{}") },
		} {
			bad := mustFact(kind)
			mutate(&bad)
			a, e := ref.Reduce(demo.Position(s.Position), bad)
			b, g := p.Reduce(s, bad)
			if e == nil || g == nil || b != s || string(a) != s.Position {
				t.Fatal("accepted corrupt fact", kind)
			}
			x, e := ref.Redact(bad, "A")
			y, g := p.Redact(bad, "A")
			if e == nil || g == nil || x != nil || y != nil {
				t.Fatal("projected corrupt fact", kind)
			}
		}
		for _, before := range []state{{}, {1, "play"}, {1, "terminal"}, {1, "unknown"}} {
			if before == s {
				continue
			}
			a, e := ref.Reduce(demo.Position(before.Position), f)
			b, g := p.Reduce(before, f)
			if e == nil || g == nil || string(a) != before.Position || b != before {
				t.Fatal("illegal transition", kind, before)
			}
		}
		s = got
	}
	for _, ns := range []string{"event", "entity", "panel"} {
		for _, kind := range []string{"genesis", "ended"} {
			for _, fields := range []wire.Fields{nil, {}, {"extra": true}} {
				if p.Allow(ns, kind, fields) != ref.Allow(ns, kind, fields) {
					t.Fatal(ns, kind, fields)
				}
			}
		}
	}
}

func TestDirectSnapshots(t *testing.T) {
	ref := demo.Original{}
	p, err := rules()
	requireOK(t, err)
	for _, pos := range []string{"play", "terminal"} {
		phase, s := demo.Position(pos), state{1, pos}
		a, e := ref.Encode(phase)
		b, g := p.Encode(s)
		if e != nil || g != nil || !bytes.Equal(a, b) {
			t.Fatal("changed snapshot", pos)
		}
		u, e := ref.Decode(b)
		v, g := p.Decode(a)
		if e != nil || g != nil || u != phase || v != s {
			t.Fatal("cross decode failed", pos)
		}
		x, e := ref.Status(phase, "A")
		y, g := p.Status(s, "A")
		requireOK(t, e)
		requireOK(t, g)
		same(t, y, x)
	}
	for _, pos := range []string{"", "unknown"} {
		_, e := ref.Encode(demo.Position(pos))
		_, g := p.Encode(state{1, pos})
		if e == nil || g == nil {
			t.Fatal("encoded", pos)
		}
	}
	for _, raw := range []string{"", "null", "{}", `{"position":"play"}`, `{"position":"play","ver":2}`,
		`{"position":"other","ver":1}`, `{"extra":0,"position":"play","ver":1}`,
		`{"position":"play","ver":1,"ver":1}`, `{"position":"terminal","ver":1}{}`} {
		_, e := ref.Decode([]byte(raw))
		_, g := p.Decode([]byte(raw))
		if e == nil || g == nil {
			t.Fatal("decoded", raw)
		}
	}
}

func TestDirectChoices(t *testing.T) {
	v := packets(t)
	ref := demo.Original{}
	p, err := rules()
	requireOK(t, err)
	for _, c := range []wire.Config{
		*v.request(t, "new").Config, {Scenario: "Single", Seats: []string{"A"}},
		{Scenario: "single"}, {Scenario: "single", Seats: []string{"B"}}, {Scenario: "single", Seats: []string{"A", "B"}},
		{Scenario: "single", Seats: []string{"A"}, Variants: wire.Fields{"extra": false}},
	} {
		f, want := demo.Start(c)
		if !reflect.DeepEqual(validateConfig(c), want) {
			t.Fatal("config denial", c)
		}
		if want == nil {
			same(t, mustFact("genesis"), f)
		}
	}
	s := state{1, "play"}
	r := v.request(t, "commit")
	for range 2 {
		a, e := ref.Decisions("play", "A")
		b, g := p.Decisions(s, "A")
		requireOK(t, e)
		requireOK(t, g)
		same(t, b, a)
		u, e := ref.Observe("play", "A")
		w, g := p.Observe(s, "A")
		requireOK(t, e)
		requireOK(t, g)
		same(t, w, u)
		x, e := ref.Expand("play", "A", "finish", r.Basis, nil, nil)
		y, g := p.Expand(s, "A", "finish", r.Basis, nil, nil)
		requireOK(t, e)
		requireOK(t, g)
		same(t, y, x)
		f, e := demo.Validate("play", "A", "finish", *r.Action)
		requireOK(t, e)
		requireOK(t, grammar().Validate(s, "A", "finish", *r.Action))
		same(t, mustFact("ended"), f)
		ev, e := ref.Redact(f, "A")
		other, g := p.Redact(f, "A")
		requireOK(t, e)
		requireOK(t, g)
		same(t, other, ev)
		b[0].Tags[0], b[0].RuleRef[0] = "changed", "changed"
		y.Options[0].Path[0].IDs[0], y.Slot.RuleRef[0], *y.Total = "changed", "changed", 0
		other.Fields["extra"], other.RuleRef[0] = true, "changed"
	}
	if ds, err := p.Decisions(s, "B"); err != nil || len(ds) != 0 {
		t.Fatal("foreign prompt")
	}
	for _, tc := range []struct{ pos, seat, key string }{{"play", "B", "finish"}, {"play", "A", "other"}, {"play", "A", ""}, {"terminal", "A", "finish"}} {
		before := state{1, tc.pos}
		_, e := ref.Expand(demo.Position(tc.pos), tc.seat, tc.key, r.Basis, nil, nil)
		_, g := p.Expand(before, tc.seat, tc.key, r.Basis, nil, nil)
		if e == nil || !reflect.DeepEqual(e, g) {
			t.Fatal("expand denial", tc)
		}
		_, want := demo.Validate(demo.Position(tc.pos), tc.seat, tc.key, *r.Action)
		if want == nil || !reflect.DeepEqual(grammar().Validate(before, tc.seat, tc.key, *r.Action), want) {
			t.Fatal("action denial", tc)
		}
	}
	cursor := "next"
	for _, path := range []wire.Path{nil, r.Action.Path, {{Name: "kind", IDs: []string{"other"}}}} {
		for _, c := range []*string{nil, &cursor} {
			_, e := ref.Expand("play", "A", "finish", r.Basis, path, c)
			_, g := p.Expand(s, "A", "finish", r.Basis, path, c)
			if !reflect.DeepEqual(e, g) {
				t.Fatal("prefix or cursor denial", path)
			}
		}
	}
	step := r.Action.Path[0]
	n := wire.Int(1)
	for _, a := range []wire.Action{
		{}, {Kind: "finish"}, {Kind: "other", Path: r.Action.Path},
		{Kind: "other", Path: wire.Path{{Name: "kind", IDs: []string{"other"}}}},
		{Kind: "finish", Path: wire.Path{{Name: "kind"}}},
		{Kind: "finish", Path: wire.Path{{Name: "other", IDs: step.IDs}}},
		{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"other"}}}},
		{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish", "other"}}}},
		{Kind: "finish", Path: wire.Path{{Name: "kind", Number: &n, IDs: step.IDs}}},
		{Kind: "finish", Path: wire.Path{step, {Name: "extra", Number: &n}}},
	} {
		_, want := demo.Validate("play", "A", "finish", a)
		if want == nil || !reflect.DeepEqual(grammar().Validate(s, "A", "finish", a), want) {
			t.Fatal("malformed leaf", a)
		}
	}
}
