// Package demo implements DESIGN §3.6. Seat A can finish exactly once.
package demo

import (
	"errors"
	"slices"

	"bge.invalid/engine/game"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/toolkit/actiontree"
	"bge.invalid/engine/wire"
)

const rule = "DEMO:rules#1"

// The zero state precedes creation. These fields are the entire snapshot.
type state struct {
	Ver      int    `json:"ver"`
	Position string `json:"position"`
}

func check(s state) error {
	if s.Ver != 1 || s.Position != "play" && s.Position != "terminal" {
		return errors.New("invalid DEMO position")
	}
	return nil
}

func rules() (game.Provider[state], error) {
	return game.Define(game.Spec[state]{
		Setup: setup, Turn: turn, Grammar: grammar(), Apply: apply,
		Reduce:  game.Facts[state](event("genesis"), event("ended")),
		Observe: observe, Redact: redact,
		Shapes: []game.Shape{{Namespace: "event", Kind: "ended"}},
		Codec:  game.Plain(check),
	})
}

func setup(tx *game.Tx[state], c wire.Config) error {
	if err := validateConfig(c); err != nil {
		return err
	}
	return event("genesis").Emit(tx, struct{}{})
}

func validateConfig(c wire.Config) error {
	switch {
	case c.Scenario != "single":
		return game.Reject("INVALID_CONFIG", "scenario", wire.Refs{rule})
	case !slices.Equal(c.Seats, []string{"A"}):
		return game.Reject("INVALID_CONFIG", "seats", wire.Refs{rule})
	case len(c.Variants) != 0:
		return game.Reject("INVALID_CONFIG", "variants", wire.Refs{rule})
	}
	return nil
}

// The engine announces creation. Only the second fact has an audience.
func event(kind string) game.FactKind[state, struct{}] {
	var before, after state
	var audience []string
	switch kind {
	case "genesis":
		after = state{1, "play"}
	case "ended":
		before, after = state{1, "play"}, state{1, "terminal"}
		audience = []string{"A"}
	default:
		return game.FactKind[state, struct{}]{}
	}
	return game.FactKind[state, struct{}]{
		Kind: kind, Ver: 1,
		Envelope: func(state, struct{}) (wire.Refs, []string) { return wire.Refs{rule}, audience },
		Reduce: func(s state, _ struct{}) (state, error) {
			if s != before {
				return s, errors.New("invalid DEMO transition")
			}
			return after, nil
		},
	}
}

func turn(s state) (*game.Turn, error) {
	if err := check(s); err != nil || s.Position == "terminal" {
		return nil, err
	}
	return &game.Turn{
		Actor: "A", Where: []wire.ID{s.Position},
		Decision: game.Decision{Key: "finish", Context: s.Position, Tags: []wire.Tag{"forced"}, RuleRef: wire.Refs{rule}},
	}, nil
}

func offered(s state, seat, key string) bool {
	return s == (state{1, "play"}) && seat == "A" && key == "finish"
}

func grammar() *game.Grammar[state] {
	return &game.Grammar[state]{Next: next, Deny: deny}
}

func next(s state, seat, key string, path wire.Path) (*actiontree.Branch, *wire.Reject) {
	if !offered(s, seat, key) {
		return nil, &wire.Reject{Code: "ILLEGAL_PREFIX", RuleRef: wire.Refs{rule}}
	}
	if len(path) > 0 {
		return nil, nil
	}
	return &actiontree.Branch{
		Slot:    wire.Slot{Name: "kind", Kind: "enum", RuleRef: wire.Refs{rule}},
		Choices: []actiontree.Choice{{ID: "finish", Label: "Finish"}},
	}, nil
}

// Preserve DEMO's published denial codes and prefix-before-cursor priority.
func deny(s state, e game.PathError) error {
	if !e.Expanding {
		return game.Reject("ILLEGAL_ACTION", "kind", wire.Refs{rule})
	}
	if e.Reject.Code == "BAD_CURSOR" && len(e.Path) == 0 && offered(s, e.Seat, e.Key) {
		return game.Reject("BAD_CURSOR", "", e.Reject.RuleRef)
	}
	return game.Reject("ILLEGAL_PREFIX", "kind", wire.Refs{rule})
}

// Only a validated Finish action reaches this callback.
func apply(tx *game.Tx[state], _, _ string, _ wire.Action) error {
	return event("ended").Emit(tx, struct{}{})
}

// The board is empty. The engine adds the viewer's prompt.
func observe(state, string) (wire.View, error) { return wire.View{}, nil }

func redact(f game.Fact, seat string) (*wire.VisibleEvent, error) {
	// DEMO envelopes are independent of the position.
	if _, err := event(f.Kind).Decode(state{}, f); err != nil {
		return nil, err
	}
	if !slices.Contains(f.Audience, seat) {
		return nil, nil
	}
	return &wire.VisibleEvent{Kind: "ended", Source: "engine", RuleRef: wire.Refs{rule}, Fields: wire.Fields{}}, nil
}

// Factory registers the one-seat conformance game.
func Factory() game.Factory {
	p, err := rules()
	if err != nil {
		panic(err)
	} // Static declaration error.
	return game.Bind(p, game.Versions{
		Game: "DEMO", GameBuild: "demo-v1", ProviderBuild: "demo-provider-v1",
		Data: "demo-data-v1", Index: "demo-index-v1", Ledger: "demo-ledger-v1",
		Storage: "storage-v1", Canon: game.CanonVersion, RNG: game.RNGVersion,
	}, "certified")
}

func Game() plugin.Game {
	return plugin.Game{ID: "DEMO", Books: []string{"DEMO"},
		GateSetups: []wire.Config{{Scenario: "single", Seats: []string{"A"}, Variants: wire.Fields{}}},
		Load: func(string) (game.Factory, error) {
			return Factory(), nil
		}}
}
