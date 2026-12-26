package main

import (
	"errors"
	"slices"

	"bge.invalid/engine/game"
	"bge.invalid/engine/toolkit/actiontree"
	"bge.invalid/engine/wire"
)

// Only the snapshot and journal contain the full position.
type state struct{ Actor, Mark, Result string }
type answer struct {
	Mark string
	Hit  bool
}

func refs() wire.Refs        { return wire.Refs{"GUESS:rules#1"} }
func valid(mark string) bool { return mark == "sun" || mark == "moon" }
func check(s state) error {
	if s == (state{Actor: "A"}) || valid(s.Mark) && (s.Actor == "B" && s.Result == "" ||
		s.Actor == "" && (s.Result == "hit" || s.Result == "miss")) {
		return nil
	}
	return errors.New("invalid position")
}

func setup(tx *game.Tx[state], c wire.Config) error {
	if c.Scenario != "duel" || !slices.Equal(c.Seats, []string{"A", "B"}) || len(c.Variants) != 0 {
		return game.Reject("INVALID_CONFIG", "config", refs())
	}
	return start().Emit(tx, struct{}{})
}

func turn(s state) (*game.Turn, error) {
	if s.Actor == "" {
		return nil, nil
	}
	return &game.Turn{Actor: s.Actor, Where: []string{"duel"},
		Decision: game.Decision{Key: "choose", Tags: []wire.Tag{"strategic"}, Context: s.Actor, RuleRef: refs()}}, nil
}

func next(s state, seat, key string, path wire.Path) (*actiontree.Branch, *wire.Reject) {
	if seat != s.Actor || key != "choose" {
		return nil, &wire.Reject{Code: "ILLEGAL_PATH", RuleRef: refs()}
	}
	if len(path) > 0 {
		return nil, nil
	}
	return &actiontree.Branch{Slot: wire.Slot{Name: "kind", Kind: "enum", RuleRef: refs()},
		Choices: []actiontree.Choice{{ID: "sun", Label: "Sun"}, {ID: "moon", Label: "Moon"}}}, nil
}

// Grammar already checked the whole submission, including direct commits.
func apply(tx *game.Tx[state], seat, _ string, a wire.Action) error {
	if seat == "A" {
		if err := tx.Boundary(wire.Stop{Reason: "other-seat", RuleRef: refs()}); err != nil {
			return err
		}
		return pick().Emit(tx, answer{Mark: a.Kind})
	}
	if err := tx.Boundary(wire.Stop{Reason: "hidden", RuleRef: refs()}); err != nil {
		return err
	}
	return guess().Emit(tx, answer{Mark: a.Kind, Hit: tx.Read().Mark == a.Kind})
}

func start() game.FactKind[state, struct{}] {
	return game.FactKind[state, struct{}]{Kind: "start", Ver: 1, Refs: refs(),
		Reduce: func(s state, _ struct{}) (state, error) {
			if s != (state{}) {
				return s, errors.New("already started")
			}
			return state{Actor: "A"}, nil
		}}
}

func pick() game.FactKind[state, answer] {
	// No Seen. Only A's board shows the mark.
	return game.FactKind[state, answer]{Kind: "pick", Ver: 1, Refs: refs(),
		Reduce: func(s state, b answer) (state, error) {
			if s != (state{Actor: "A"}) || !valid(b.Mark) || b.Hit {
				return s, errors.New("invalid pick")
			}
			return state{Actor: "B", Mark: b.Mark}, nil
		}}
}

func guess() game.FactKind[state, answer] {
	return game.FactKind[state, answer]{Kind: "guess", Ver: 1, Refs: refs(),
		Seen: []string{"A", "B"},
		Show: func(b answer, seat string) *wire.VisibleEvent {
			return &wire.VisibleEvent{Kind: result(b), Source: "engine", Fields: wire.Fields{}, RuleRef: refs()}
		},
		Reduce: func(s state, b answer) (state, error) {
			if s.Actor != "B" || !valid(b.Mark) || b.Hit != (s.Mark == b.Mark) {
				return s, errors.New("invalid guess")
			}
			return state{Mark: s.Mark, Result: result(b)}, nil
		}}
}

func result(b answer) string {
	if b.Hit {
		return "hit"
	}
	return "miss"
}

func observe(s state, seat string) (wire.View, error) {
	var v wire.View
	if seat == "A" && s.Mark != "" {
		v.Panels = []wire.Panel{{ID: "choice", Widget: "mark", Props: wire.Fields{"value": s.Mark}}}
	}
	return v, nil
}
