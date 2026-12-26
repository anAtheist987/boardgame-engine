// Package examples implements DESIGN §3.6 for the Go stdio example.
// games/demo exposes only a Factory, so this provider is independently
// typed and tested against that registration as a black box.
package examples

import (
	"bytes"
	"errors"
	"slices"

	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

type Demo struct{}

const ref = "DEMO:rules#1"

var invalid = errors.New("invalid DEMO transition")

func fact(kind string) game.Fact {
	f := game.Fact{Kind: kind, Ver: 1, RuleRef: wire.Refs{ref}, Audience: []string{}, Body: []byte("{}")}
	if kind == "ended" {
		f.Audience = []string{"A"}
	}
	return f
}

func (Demo) Setup(tx *game.Tx[string], c wire.Config) error {
	switch {
	case c.Scenario != "single":
		return game.Reject("INVALID_CONFIG", "scenario", wire.Refs{ref})
	case !slices.Equal(c.Seats, []string{"A"}):
		return game.Reject("INVALID_CONFIG", "seats", wire.Refs{ref})
	case len(c.Variants) != 0:
		return game.Reject("INVALID_CONFIG", "variants", wire.Refs{ref})
	}
	return tx.Emit(fact("genesis"))
}

func valid(f game.Fact) bool {
	return (f.Kind == "genesis" || f.Kind == "ended") && f.Ver == 1 && slices.Equal(f.RuleRef, wire.Refs{ref}) &&
		f.Audience != nil && slices.Equal(f.Audience, fact(f.Kind).Audience) && string(f.Body) == "{}"
}
func (Demo) Reduce(p string, f game.Fact) (string, error) {
	if valid(f) {
		if p == "" && f.Kind == "genesis" {
			return "play", nil
		}
		if p == "play" && f.Kind == "ended" {
			return "terminal", nil
		}
	}
	return p, invalid
}

func (Demo) Decisions(p, seat string) ([]game.Decision, error) {
	if p != "play" || seat != "A" {
		return nil, nil
	}
	return []game.Decision{{Key: "finish", Context: p, Join: "ordered", Tags: []string{"forced"}, RuleRef: wire.Refs{ref}}}, nil
}

func (Demo) Expand(p, seat, key, basis string, path wire.Path, cursor *string) (wire.ActionNode, error) {
	if p != "play" || seat != "A" || key != "finish" || len(path) > 0 {
		return wire.ActionNode{}, game.Reject("ILLEGAL_PREFIX", "kind", wire.Refs{ref})
	}
	if cursor != nil {
		return wire.ActionNode{}, game.Reject("BAD_CURSOR", "", wire.Refs{"BGE:wire#cursor"})
	}
	n := int64(1)
	return wire.ActionNode{Slot: wire.Slot{Name: "kind", Kind: "enum", RuleRef: wire.Refs{ref}},
		Options: []wire.Option{{ID: "finish", Label: "Finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}, Leaf: true}},
		Total:   &n, Completeness: "exact"}, nil
}
func (Demo) Apply(tx *game.Tx[string], seat, key string, a wire.Action) error {
	if tx.Read() != "play" || seat != "A" || key != "finish" || a.Kind != "finish" || len(a.Path) != 1 || a.Path[0].Name != "kind" ||
		a.Path[0].Number != nil || !slices.Equal(a.Path[0].IDs, []string{"finish"}) {
		return game.Reject("ILLEGAL_ACTION", "kind", wire.Refs{ref})
	}
	return tx.Emit(fact("ended"))
}
func (Demo) Redact(f game.Fact, seat string) (*wire.VisibleEvent, error) {
	if !valid(f) {
		return nil, invalid
	}
	if seat != "A" || f.Kind != "ended" {
		return nil, nil
	}
	return &wire.VisibleEvent{Kind: "ended", Source: "engine", Fields: wire.Fields{}, RuleRef: wire.Refs{ref}}, nil
}
func (Demo) Allow(ns, kind string, f wire.Fields) bool {
	return ns == "event" && kind == "ended" && len(f) == 0
}
func (Demo) Observe(string, string) (wire.View, error) { return wire.View{}, nil }
func (Demo) Status(p, seat string) (game.Status, error) {
	if seat != "A" {
		return game.Status{}, invalid
	}
	if p == "play" {
		return game.Status{Where: []string{p}}, nil
	}
	if p == "terminal" {
		return game.Status{Terminal: true}, nil
	}
	return game.Status{}, invalid
}
func (Demo) Encode(p string) ([]byte, error) {
	if p != "play" && p != "terminal" {
		return nil, invalid
	}
	return wire.Canonical(map[string]any{"position": p, "ver": 1})
}
func (g Demo) Decode(b []byte) (string, error) {
	for _, p := range []string{"play", "terminal"} {
		if v, _ := g.Encode(p); bytes.Equal(b, v) {
			return p, nil
		}
	}
	return "", invalid
}
