//go:build bge_test

package cli

import (
	"bge.invalid/engine/plugin"
	"flag"
	"io"
	"slices"

	"bge.invalid/engine/game"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/invariants"
	"bge.invalid/engine/gate/privacy"
	"bge.invalid/engine/gate/testgame"
)

func flags(fs *flag.FlagSet) *string { return fs.String("mutant", "", "negative control on TESTGAME") }
func allowed(id, v string) bool {
	return v == "" || id == "TESTGAME" && slices.Contains([]string{"label", "view", "total", "draw", "prefix", "reject", "extra", "reduce", "encode"}, v)
}
func child(a gate.Adapter)            { invariants.Child(a) }
func subject(v string) *testgame.Game { return testgame.Mutant(v) }
func partitions(id string) []evidence.Partition {
	var parts []evidence.Partition
	if id == "TESTGAME" {
		for _, s := range testgame.Config().Seats {
			parts = append(parts, evidence.Partition{Owner: s, Label: "hand." + s, Token: testgame.Marker(s)})
		}
	}
	return parts
}
func private(a gate.Adapter, p evidence.Plan, i int, n uint64) evidence.Unit {
	return privacy.Capture(a, i, n, p.Partitions)
}

func marked(v string) game.Factory {
	return game.Bind[testgame.State](testgame.Marked(v), testgame.Versions(), "uncertified")
}

func reportHooks(io.Writer, string) {}

func pairedCatalog(games []plugin.Game) []plugin.Game {
	for _, g := range games {
		if g.ID == "TESTGAME" {
			return games
		}
	}
	g := testgame.Plugin()
	g.GatePrivacy = testgame.Markers
	return append(slices.Clone(games), g)
}
