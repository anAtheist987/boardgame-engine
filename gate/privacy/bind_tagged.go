//go:build bge_test

package privacy

import (
	"errors"
	"slices"

	"bge.invalid/engine/game"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/wire"
)

func Registered(a gate.Adapter) bool { return a.Game.GatePrivacy != nil }

func Disclosures(a gate.Adapter, i int) ([]string, bool) {
	if a.Game.GateDisclosures == nil {
		return nil, false
	}
	return slices.Clone(a.Game.GateDisclosures(a.Setups[i])), true
}

// Bind selects a disposable marked factory for just this setup. Keep the
// ordinary loader for all other gates and check the pins on every fresh fold.
func Bind(a gate.Adapter, i int) (gate.Adapter, []evidence.Partition, error) {
	bad := errors.New("privacy: invalid setup markers")
	if !Registered(a) || i < 0 || i >= len(a.Setups) {
		return a, nil, bad
	}
	cfg := a.Setups[i]
	ordinary, err := a.Factory()
	if err != nil {
		return a, nil, bad
	}
	profile, err := a.Game.GatePrivacy(cfg)
	if err != nil || profile.Load == nil || len(profile.Partitions) == 0 {
		return a, nil, bad
	}
	var parts []evidence.Partition
	for _, p := range profile.Partitions {
		if !slices.Contains(cfg.Seats, p.Owner) || !wire.ValidID(p.Owner) || !wire.ValidID(p.Label) || p.Token == "" {
			return a, nil, bad
		}
		for _, old := range parts {
			if old.Label == p.Label || old.Token == p.Token {
				return a, nil, bad
			}
		}
		parts = append(parts, evidence.Partition(p))
	}
	a.Game.Load = func(root string) (game.Factory, error) {
		f, err := profile.Load(root)
		if err != nil || f.Versions != ordinary.Versions || f.Privacy != ordinary.Privacy || f.Open == nil {
			return game.Factory{}, bad
		}
		return f, nil
	}
	if _, err := a.Factory(); err != nil {
		return a, nil, bad
	}
	return a, parts, nil
}
