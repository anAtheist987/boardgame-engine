// Test overlay only. The pinned rules, original provider and journal format
// stay untouched. Reuse title decisions, action branches and transitions.
package play

import (
	"bytes"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/toolkit/actiontree"
	"bge.invalid/engine/wire"
	g "bge.invalid/games/his/generated"
)

func hisGrammar() *game.Grammar[State] {
	return &game.Grammar[State]{
		Order: "his-v1",
		Next: func(s State, seat, key string, p wire.Path) (*actiontree.Branch, *wire.Reject) {
			if key != s.key() || seat != string(s.Head.Actor) {
				slot := "kind"
				return nil, &wire.Reject{Code: "INVALID_TIMING", Slot: &slot, RuleRef: s.ref()}
			}
			return s.nextSlot(p)
		},
		Deny: func(s State, e game.PathError) error { return s.reject(e.Reject, e.Path) },
	}
}

func hisOpening() game.FactKind[State, opening] {
	return game.FactKind[State, opening]{
		Kind: "his_setup", Ver: 1,
		Envelope: func(State, opening) (wire.Refs, []string) {
			return g.Refs(g.RefRules13_2Example, g.RefRules11_1, g.RefRules5_1), nil
		},
		Reduce: func(s State, o opening) (State, error) {
			v := wire.Fields{string(o.Active) + "Cp": o.CP, "ottomanCavalryPresent": o.Cavalry, "hiddenHands": o.Hidden}
			valid, err := configuration(wire.Config{Scenario: o.Scenario, Seats: o.Seats, Variants: v})
			if err != nil || s.Version != 0 || !sameBody(valid, o) {
				return s, fault()
			}
			return initial(valid)
		},
	}
}

func sameBody(a, b any) bool {
	x, e := wire.Canonical(a)
	y, f := wire.Canonical(b)
	return e == nil && f == nil && bytes.Equal(x, y)
}

func hisChange(kind string) game.FactKind[State, payload] {
	return game.FactKind[State, payload]{
		Kind: kind, Ver: 1,
		Envelope: func(s State, _ payload) (wire.Refs, []string) { return factRefs(s, kind), s.Seats },
		Reduce: func(s State, b payload) (State, error) {
			n, fields, err := transition(s, kind, b.Change)
			if err != nil || b.Instance != s.Head.ID || b.Actor != s.Head.Actor || !sameBody(fields, b.Fields) {
				return s, fault()
			}
			return n, nil
		},
	}
}

func hisRules(t *testing.T) game.Provider[State] {
	t.Helper()
	prev := slimProvider(t)
	start := hisOpening()
	rules := []game.FactRule[State]{start}
	changes := map[string]game.FactKind[State, payload]{}
	for _, shape := range slimShapes() {
		if shape.Namespace == "event" {
			k := hisChange(shape.Kind)
			changes[k.Kind] = k
			rules = append(rules, k)
		}
	}
	p, err := game.Define(game.Spec[State]{
		Setup: func(tx *game.Tx[State], cfg wire.Config) error {
			o, err := configuration(cfg)
			if err != nil {
				return err
			}
			return start.Emit(tx, o)
		},
		Decisions: prev.Decisions, Status: prev.Status, Observe: prev.Observe, Redact: prev.Redact,
		Shapes: slimShapes(), Codec: game.Codec[State]{Encode: prev.Encode, Decode: prev.Decode},
		Grammar: hisGrammar(), Reduce: game.Facts(rules...),
		Apply: func(tx *game.Tx[State], _, _ string, a wire.Action) error {
			s := tx.Read()
			kind, c := s.outcome(a)
			if a.Kind == "response.play" {
				if err := tx.Boundary(wire.Stop{Reason: "hidden", RuleRef: responseRefs(c.Card)}); err != nil {
					return err
				}
			}
			actor := s.Head.Actor
			for {
				for i := 0; i < s.diceCount(kind); i++ {
					n, err := tx.Draw(6, factRefs(s, kind))
					if err != nil {
						return err
					}
					c.Dice = append(c.Dice, int(n)+1)
				}
				_, fields, err := transition(s, kind, c)
				if err != nil {
					return err
				}
				if err := changes[kind].Emit(tx, payload{s.Head.ID, s.Head.Actor, c, fields}); err != nil {
					return err
				}
				s = tx.Read()
				if s.Head.At == done {
					return nil
				}
				if s.Head.Actor != "" {
					if s.Head.Actor != actor {
						return tx.Boundary(wire.Stop{Reason: "other-seat", RuleRef: s.ref()})
					}
					return nil
				}
				kind, c = automatic(s), change{}
				if kind == "retreated" {
					c.To = s.Move.From
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}
