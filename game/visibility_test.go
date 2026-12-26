package game_test

import (
	"bytes"
	"slices"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

func TestFactHandlersRequireExplicitProjection(t *testing.T) {
	k := game.FactKind[state, deal]{
		Kind: "deal", Ver: 1, Refs: wire.Refs{"TEST:rules#1"},
		Reduce: func(s state, b deal) (state, error) { return s, nil },
	}
	rules := spec()
	rules.Reduce, rules.Redact = game.FactHandlers[state](k)
	mustDefine(t, rules) // All facts internal is a valid policy.
	rules.Redact = nil
	if _, err := game.Define(rules); err == nil {
		t.Fatal("omitted Redact")
	}
	reject := func(kinds ...game.FactRule[state]) {
		t.Helper()
		rules.Reduce, rules.Redact = game.FactHandlers[state](kinds...)
		if _, err := game.Define(rules); err == nil || rules.Reduce != nil || rules.Redact != nil {
			t.Fatal("accepted incomplete or ambiguous fact declarations")
		}
	}
	reject()
	reject(k, nil)
	reject(k, k)
	bad := k
	bad.Seen = []string{"A"}
	reject(bad)
	bad.Show = func(deal, string) *wire.VisibleEvent { return nil }
	for _, seats := range [][]string{nil, {}, {"A", "A"}, {"bad id"}} {
		bad.Seen = seats
		reject(bad)
	}
	bad = k
	bad.Refs = wire.Refs{"bad ref"}
	reject(bad)
	bad = k
	bad.Envelope = func(s state, b deal) (wire.Refs, []string) { return k.Refs, []string{"A"} }
	reject(bad) // Two sources for citations.
	bad.Refs = nil
	reject(bad) // Dynamic envelope requires custom redaction.
	rules = spec()
	rules.Reduce = game.Facts[state](bad)
	mustDefine(t, rules)
}

func TestFactHandlersDispatchAndAudience(t *testing.T) {
	refs := wire.Refs{"TEST:rules#1"}
	seats := []string{"B", "A"}
	calls := 0
	draw := game.FactKind[int, deal]{
		Kind: "draw", Ver: 2, Refs: refs, Seen: seats,
		Show: func(b deal, seat string) *wire.VisibleEvent {
			calls++
			fields := wire.Fields{}
			if seat == "A" {
				fields["card"] = b.ID
			}
			return &wire.VisibleEvent{Kind: "drawn", Fields: fields}
		},
		Reduce: func(n int, b deal) (int, error) { return n + b.Count, nil },
	}
	type note struct{ Text string }
	tell := game.FactKind[int, note]{
		Kind: "tell", Ver: 1, Refs: refs, Seen: []string{"B"},
		Show: func(b note, seat string) *wire.VisibleEvent {
			calls++
			return &wire.VisibleEvent{Kind: "message", Fields: wire.Fields{"text": b.Text}}
		},
		Reduce: func(n int, _ note) (int, error) { return n, nil },
	}
	reduce, redact := game.FactHandlers[int](draw, tell)
	f, err := draw.Fact(0, deal{"moon", 2})
	if err != nil || !slices.Equal(f.Audience, []string{"A", "B"}) || seats[0] != "B" {
		t.Fatal("expected a detached sorted audience", err)
	}
	g, err := tell.Fact(2, note{"turn"})
	if err != nil {
		t.Fatal(err)
	}
	seats[0], refs[0], draw.Show = "C", "TEST:rules#2", nil
	for _, fact := range []game.Fact{f, g} {
		if n, err := reduce(0, fact); err != nil || n != map[string]int{"draw": 2, "tell": 0}[fact.Kind] {
			t.Fatal("wrong reduction", n, err)
		}
	}
	a, err := redact(f, "A")
	if err != nil || a == nil || a.Kind != "drawn" || a.Fields["card"] != "moon" {
		t.Fatal("missing owner projection", err)
	}
	b, err := redact(f, "B")
	if err != nil || b == nil || b.Kind != "drawn" || len(b.Fields) != 0 {
		t.Fatal("disclosed card to B", err)
	}
	msg, err := redact(g, "B")
	if err != nil || msg == nil || msg.Kind != "message" || msg.Fields["text"] != "turn" {
		t.Fatal("wrong typed projection", err)
	}
	if event, err := redact(g, "A"); event != nil || err != nil {
		t.Fatal("disclosed private message", err)
	}
	if event, err := redact(f, "C"); event != nil || err != nil {
		t.Fatal("recipient list aliased its input", err)
	}
	for _, mutate := range []func(*game.Fact){
		func(f *game.Fact) { f.Kind = "unknown" },
		func(f *game.Fact) { f.Ver++ },
		func(f *game.Fact) { f.RuleRef = wire.Refs{"TEST:rules#2"} },
		func(f *game.Fact) { f.Audience = nil },
		func(f *game.Fact) { f.Audience = []string{"A", "C"} },
		func(f *game.Fact) { f.Audience = []string{"B", "A"} },
		func(f *game.Fact) { f.Audience = []string{"A", "A"} },
		func(f *game.Fact) { f.Body = g.Body },
		func(f *game.Fact) { f.Body = append(bytes.Clone(f.Body), ' ') },
		func(f *game.Fact) { f.Body = []byte(`{"Count":2,"ID":"moon","ID":"sun"}`) },
	} {
		bad := f
		mutate(&bad)
		if event, err := redact(bad, "A"); event != nil || err == nil {
			t.Fatal("projected a forged fact")
		}
		if n, err := reduce(1, bad); n != 1 || err == nil {
			t.Fatal("reduced a forged fact")
		}
	}
	if calls != 3 {
		t.Fatal("Show ran outside the declared audience or before validation")
	}
}
