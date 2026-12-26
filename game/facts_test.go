package game_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

type deal struct {
	ID    string
	Count int
}

func TestTypedFactDynamicNumber(t *testing.T) {
	k := game.FactKind[int, wire.Fields]{
		Kind: "count", Ver: 1,
		Envelope: func(int, wire.Fields) (wire.Refs, []string) { return wire.Refs{"TEST:rules#1"}, nil },
		Reduce:   func(n int, _ wire.Fields) (int, error) { return n, nil },
	}
	f, err := k.Fact(0, wire.Fields{"n": wire.MaxInt})
	if err != nil {
		t.Fatal(err)
	}
	got, err := k.Decode(0, f)
	if err != nil || got["n"] != json.Number("9007199254740991") {
		t.Fatalf("dynamic integer changed: %v, %v", got, err)
	}
	for _, suffix := range []string{" ", "{}"} {
		bad := f
		bad.Body = append(bytes.Clone(f.Body), suffix...)
		if _, err := k.Decode(0, bad); err == nil {
			t.Fatal("accepted trailing bytes")
		}
	}
}

func TestTypedFacts(t *testing.T) {
	seats := []string{"B", "A"}
	refs := wire.Refs{"TEST:rules#1"}
	calls := 0
	k := game.FactKind[int, deal]{Kind: "deal", Ver: 2, Envelope: func(n int, b deal) (wire.Refs, []string) {
		if n == 0 || b.ID == "other" {
			return refs, nil
		}
		return refs, seats
	}, Reduce: func(n int, b deal) (int, error) {
		calls++
		if b.Count <= 0 {
			return -1, errors.New("invalid deal")
		}
		return n + b.Count, nil
	}}
	open := game.FactKind[int, struct{}]{Kind: "open", Ver: 1, Envelope: func(int, struct{}) (wire.Refs, []string) { return refs, nil }, Reduce: func(int, struct{}) (int, error) { return 1, nil }}
	if game.Facts[int]() != nil || game.Facts[int](k, k) != nil || game.Facts[int](nil) != nil {
		t.Fatal("bad registry")
	}
	for _, change := range []func(*game.FactKind[int, deal]){
		func(k *game.FactKind[int, deal]) { k.Ver = 0 }, func(k *game.FactKind[int, deal]) { k.Ver = wire.MaxInt + 1 },
		func(k *game.FactKind[int, deal]) { k.Kind = "kernel.undo" }, func(k *game.FactKind[int, deal]) { k.Kind = "bad id" },
		func(k *game.FactKind[int, deal]) { k.Envelope = nil }, func(k *game.FactKind[int, deal]) { k.Reduce = nil },
	} {
		bad := k
		change(&bad)
		if game.Facts[int](bad) != nil {
			t.Fatal("invalid declaration")
		}
	}
	reduce := game.Facts[int](open, k)
	f, err := open.Fact(0, struct{}{})
	if err != nil || f.Audience == nil || len(f.Audience) != 0 {
		t.Fatal("genesis", err)
	}
	if n, err := reduce(0, f); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	f.Audience = nil
	if _, err := reduce(0, f); err == nil {
		t.Fatal("missing audience")
	}
	f, err = k.Fact(1, deal{"one", 2})
	if err != nil || !bytes.Equal(f.Body, []byte(`{"Count":2,"ID":"one"}`)) || !slices.Equal(f.Audience, []string{"A", "B"}) || seats[0] != "B" {
		t.Fatal("encoding", err)
	}
	if n, err := reduce(1, f); err != nil || n != 3 || calls != 1 {
		t.Fatal("reduction", err)
	}
	if _, err := reduce(0, f); err == nil {
		t.Fatal("audience from wrong state")
	}
	for _, mutate := range []func(*game.Fact){
		func(f *game.Fact) { f.Kind = "missing" }, func(f *game.Fact) { f.Ver++ }, func(f *game.Fact) { f.RuleRef = wire.Refs{"TEST:rules#2"} },
		func(f *game.Fact) { f.Audience = seats }, func(f *game.Fact) { f.Audience = []string{"A"} }, func(f *game.Fact) { f.Audience = []string{"A", "A"} },
	} {
		bad := f
		mutate(&bad)
		if n, err := reduce(1, bad); err == nil || n != 1 {
			t.Fatal("accepted envelope")
		}
	}
	for _, body := range []string{"", "null", "{}", "[]", string(f.Body) + " ", string(f.Body) + "{}", `{"ID":"one","Count":2}`, `{"Count":2,"ID":"other"}`, `{"Count":2,"ID":"one","unknown":0}`, `{"Count":2,"ID":"one","ID":"one"}`, `{"Count":2,"id":"one"}`, `{"Count":2.0,"ID":"one"}`, `{"Count":2,"ID":null}`} {
		bad := f
		bad.Body = []byte(body)
		if n, err := reduce(1, bad); err == nil || n != 1 {
			t.Fatal("accepted body", body)
		}
	}
	if calls != 1 {
		t.Fatal("ran transition before verification")
	}
	illegal, _ := k.Fact(1, deal{"one", 0})
	if n, err := reduce(1, illegal); err == nil || n != 1 {
		t.Fatal("illegal transition changed state")
	}
	k.Kind = "newName"
	if n, err := reduce(1, f); err != nil || n != 3 {
		t.Fatal("registry aliased declaration")
	}
	seats[0] = "A"
	if _, err := k.Fact(1, deal{}); err == nil {
		t.Fatal("duplicate audience")
	}
	refs[0] = "invalid"
	if _, err := open.Fact(0, struct{}{}); err == nil {
		t.Fatal("invalid citation")
	}
	if f.RuleRef[0] != "TEST:rules#1" || f.Audience[1] != "B" {
		t.Fatal("aliased envelope")
	}
}
