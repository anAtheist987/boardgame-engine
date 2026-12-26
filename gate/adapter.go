// Package gate describes a title to the gate drivers. A constructor returns
// a fresh factory so even stateful bugs are tested across fresh instances.
package gate

import (
	"errors"
	"slices"

	"bge.invalid/engine/game"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/wire"
)

type Adapter struct {
	Game   plugin.Game
	Root   string // installation root passed to the loader
	Setups []wire.Config
	// Script supplies a fixed tape including new. A nil tape selects seeded play.
	Script func(setup int) []wire.Request
	Limits Limits
}

// Factory repeats registration on every fresh fold, including the ID check.
func (a Adapter) Factory() (game.Factory, error) {
	fs, _, err := plugin.Resolve(a.Root, a.Game)
	if err != nil || len(fs) != 1 || fs[0].Open == nil {
		return game.Factory{}, errors.New("gate: unavailable game")
	}
	return fs[0], nil
}

type Limits = plugin.GateLimits

const MaxDecisions = 2000

// Registration carries an adapter's seeded setups and budgets into bgecmd.
// Scripted tapes remain a library feature.
func (a Adapter) Registration() plugin.Game {
	g := a.Game
	g.GateSetups, g.GateLimits = a.Setups, a.Limits
	return g
}

// Creator resolves an optional opening seat without rotating the roster.
func (a Adapter) Creator(index int) (string, error) {
	if index < 0 || index >= len(a.Setups) || len(a.Setups[index].Seats) == 0 {
		return "", errors.New("gate: missing setup")
	}
	seats := a.Setups[index].Seats
	if ranges := a.Game.GateSchedule; len(ranges) > 0 {
		if len(ranges) != len(a.Setups) {
			return "", errors.New("gate: incomplete setup schedule")
		}
		if seat := ranges[index].Creator; seat != "" {
			if !slices.Contains(seats, seat) {
				return "", errors.New("gate: unknown creator")
			}
			return seat, nil
		}
	}
	return seats[0], nil
}
