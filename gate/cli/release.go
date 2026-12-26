//go:build !bge_test

package cli

import (
	"bge.invalid/engine/plugin"
	"flag"
	"fmt"
	"io"

	"bge.invalid/engine/game"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/privacy"
	"bge.invalid/engine/gate/testgame"
)

func flags(*flag.FlagSet) *string            { return new(string) }
func allowed(_, v string) bool               { return v == "" }
func child(gate.Adapter)                     {}
func subject(string) *testgame.Game          { return &testgame.Game{} }
func partitions(string) []evidence.Partition { return nil }
func private(_ gate.Adapter, p evidence.Plan, _ int, _ uint64) evidence.Unit {
	if p.Pins.Game == "DEMO" {
		return evidence.Unit{Reason: "not-applicable"}
	}
	return privacy.Unavailable()
}

func marked(string) game.Factory { return testgame.Factory() }
func reportHooks(out io.Writer, kind string) {
	switch kind {
	case "invariants":
		fmt.Fprintln(out, "crash recovery unavailable (requires bge_test)")
	}
}

func pairedCatalog(games []plugin.Game) []plugin.Game {
	return games
}
