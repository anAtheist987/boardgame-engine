package game_test

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

type state struct {
	Version int
	Items   []int
}

func spec() game.Spec[state] {
	return game.Spec[state]{
		Setup: func(*game.Tx[state], wire.Config) error { return nil },
		Expand: func(state, string, string, string, wire.Path, *string) (wire.ActionNode, error) {
			return wire.ActionNode{}, nil
		},
		Apply:   func(*game.Tx[state], string, string, wire.Action) error { return nil },
		Reduce:  func(s state, _ game.Fact) (state, error) { return s, nil },
		Observe: func(state, string) (wire.View, error) { return wire.View{}, nil },
		Redact:  func(game.Fact, string) (*wire.VisibleEvent, error) { return nil, nil },
		Turn: func(s state) (*game.Turn, error) {
			if s.Version == 0 {
				return nil, errors.New("bad state")
			}
			if len(s.Items) == 0 {
				return nil, nil
			}
			return &game.Turn{Actor: "A", Where: []string{"play"},
				Decision: game.Decision{Key: "pick", Context: "one", Tags: []string{"forced"}, RuleRef: wire.Refs{"TEST:rules#1"}}}, nil
		},
		Codec: game.Plain(func(s state) error {
			if s.Version != 1 {
				return errors.New("bad version")
			}
			return nil
		}),
	}
}

func mustDefine(t *testing.T, s game.Spec[state]) game.Provider[state] {
	t.Helper()
	p, err := game.Define(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDefineFailsClosed(t *testing.T) {
	for i, change := range []func(*game.Spec[state]){
		func(s *game.Spec[state]) { s.Setup = nil },
		func(s *game.Spec[state]) { s.Expand = nil },
		func(s *game.Spec[state]) { s.Apply = nil },
		func(s *game.Spec[state]) { s.Reduce = nil },
		func(s *game.Spec[state]) { s.Observe = nil },
		func(s *game.Spec[state]) { s.Redact = nil },
		func(s *game.Spec[state]) { s.Turn = nil },
		func(s *game.Spec[state]) { s.Codec = game.Plain[state](nil) },
		func(s *game.Spec[state]) { s.Codec.Encode = nil },
		func(s *game.Spec[state]) { s.Codec.Decode = nil },
		func(s *game.Spec[state]) {
			s.Status = func(state, string) (game.Status, error) { return game.Status{}, nil }
		},
		func(s *game.Spec[state]) {
			s.Turn = nil
			s.Decisions = func(state, string) ([]game.Decision, error) { return nil, nil }
		},
		func(s *game.Spec[state]) {
			s.Allow = func(string, string, wire.Fields) bool { return true }
			s.Shapes = []game.Shape{}
		},
	} {
		s := spec()
		change(&s)
		if p, err := game.Define(s); err == nil || p != nil {
			t.Fatalf("accepted incomplete or ambiguous spec %d", i)
		}
	}
	if mustDefine(t, spec()).Allow("event", "any", nil) {
		t.Fatal("missing declarations permitted a projection")
	}
}

func TestDefineOrdered(t *testing.T) {
	s := state{1, []int{2}}
	p := mustDefine(t, spec())
	for _, seat := range []string{"A", "B"} {
		ds, err := p.Decisions(s, seat)
		if err != nil || seat == "A" && (len(ds) != 1 || !game.ValidDecision(ds[0]) || ds[0].Join != "ordered") || seat == "B" && len(ds) != 0 {
			t.Fatal(seat, ds, err)
		}
		st, err := p.Status(s, seat)
		if err != nil || st.Terminal || !slices.Equal(st.Where, []string{"play"}) ||
			seat == "A" && len(st.WaitingOn) != 0 || seat == "B" && !slices.Equal(st.WaitingOn, []string{"A"}) {
			t.Fatal(seat, st, err)
		}
		last := state{Version: 1}
		if st, err := p.Status(last, seat); err != nil || !st.Terminal || len(st.WaitingOn) != 0 {
			t.Fatal("terminal status", st, err)
		}
		if ds, err := p.Decisions(last, seat); err != nil || len(ds) != 0 {
			t.Fatal("terminal prompt", ds, err)
		}
	}
	if _, err := p.Status(state{}, "A"); err == nil {
		t.Fatal("lost status fault")
	}
	if _, err := p.Decisions(state{}, "A"); err == nil {
		t.Fatal("lost decision fault")
	}
	x := spec()
	x.Turn = func(state) (*game.Turn, error) {
		return &game.Turn{Actor: "A", WaitForSelf: true, Decision: game.Decision{Join: "all"}}, nil
	}
	p = mustDefine(t, x)
	if st, err := p.Status(s, "A"); err != nil || !slices.Equal(st.WaitingOn, []string{"A"}) {
		t.Fatal(st, err)
	}
	if _, err := p.Decisions(s, "A"); err == nil {
		t.Fatal("silently collapsed a join")
	}
}

func TestDefineOverrides(t *testing.T) {
	x := spec()
	x.Turn = nil
	x.Decisions = func(state, string) ([]game.Decision, error) {
		w, err := game.Open("all", []string{"A", "B"})
		return []game.Decision{{Key: "answers", Join: w.Join, Window: &w}}, err
	}
	x.Status = func(state, string) (game.Status, error) { return game.Status{Shared: "public", Amend: true}, nil }
	x.Allow = func(ns, kind string, f wire.Fields) bool { return ns == "panel" && kind == "pair" && f["a"] == f["b"] }
	x.Codec = game.Codec[state]{
		Encode: func(state) ([]byte, error) { return []byte("1"), nil },
		Decode: func([]byte) (state, error) { return state{Version: 42}, nil },
	}
	p := mustDefine(t, x)
	ds, err := p.Decisions(state{}, "B")
	if err != nil || len(ds) != 1 || ds[0].Window == nil || !slices.Equal(ds[0].Window.Eligible(), []string{"A", "B"}) {
		t.Fatal(ds, err)
	}
	if st, err := p.Status(state{}, "B"); err != nil || !st.Amend || st.Shared != "public" {
		t.Fatal(st, err)
	}
	if !p.Allow("panel", "pair", wire.Fields{"a": 1, "b": 1}) || p.Allow("panel", "pair", wire.Fields{"a": 1, "b": 2}) {
		t.Fatal("lost custom predicate")
	}
	raw, err := p.Encode(state{})
	if err != nil || string(raw) != "1" {
		t.Fatal(string(raw), err)
	}
	if s, err := p.Decode(raw); err != nil || s.Version != 42 {
		t.Fatal(s, err)
	}
}

func TestDefineShapes(t *testing.T) {
	id := game.Field{Name: "id", Check: func(v any) bool { s, ok := v.(string); return ok && wire.ValidID(s) }}
	flag := game.Field{Name: "paid", Optional: true, Check: func(v any) bool { _, ok := v.(bool); return ok }}
	x := spec()
	x.Shapes = []game.Shape{{Namespace: "entity", Kind: "piece", Fields: []game.Field{id, flag}}, {Namespace: "event", Kind: "placed"}}
	p := mustDefine(t, x)
	x.Shapes[0].Fields[0].Check = func(any) bool { return true }
	x.Shapes[1].Kind = "other"
	if !p.Allow("event", "placed", nil) || !p.Allow("entity", "piece", wire.Fields{"id": "a"}) || !p.Allow("entity", "piece", wire.Fields{"id": "a", "paid": false}) {
		t.Fatal("lost declaration")
	}
	for _, f := range []wire.Fields{nil, {"paid": true}, {"id": "bad id"}, {"id": 9}, {"id": "a", "paid": 1}, {"id": "a", "extra": true}} {
		if p.Allow("entity", "piece", f) {
			t.Fatal("allowed", f)
		}
	}
	if p.Allow("event", "other", nil) || p.Allow("panel", "placed", nil) || p.Allow("event", "placed", wire.Fields{"a": true}) {
		t.Fatal("wrong kind, namespace or field")
	}
	for _, fields := range [][]game.Field{{id, id}, {{Name: "id"}}, {{Check: id.Check}}} {
		x.Shapes[0].Fields = fields
		if _, err := game.Define(x); err == nil {
			t.Fatal("invalid field accepted")
		}
	}
	for _, v := range []game.Shape{{Namespace: "zone", Kind: "piece"}, {Namespace: "event"}, {Namespace: "event", Kind: "other"}} {
		x.Shapes[0] = v
		if _, err := game.Define(x); err == nil {
			t.Fatal("invalid shape accepted", v)
		}
	}
}

func TestDefinePlain(t *testing.T) {
	p := mustDefine(t, spec())
	s := state{1, []int{2}}
	raw, err := p.Encode(s)
	if err != nil || string(raw) != `{"Items":[2],"Version":1}` {
		t.Fatal(string(raw), err)
	}
	got, err := p.Decode(raw)
	if err != nil || got.Version != 1 || !slices.Equal(got.Items, s.Items) {
		t.Fatal(got, err)
	}
	got.Items[0] = 9
	if s.Items[0] != 2 || bytes.Contains(raw, []byte("9")) {
		t.Fatal("aliased decoded state")
	}
	if _, err = p.Encode(state{}); err == nil {
		t.Fatal("encoded invalid version")
	}
	for _, bad := range []string{"", "null", "{}", string(raw) + " ", string(raw) + "{}", `{"Items":[],"Version":2}`, `{"Items":null,"Version":1}`,
		`{"Items":[],"Version":1,"unknown":true}`, `{"Items":[],"Version":1,"Version":1}`, `{"Version":1,"Items":[]}`} {
		if _, err := p.Decode([]byte(bad)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
