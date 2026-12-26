// Package white is for a title's own white-box reducer tests only.
// Facts can contain secrets. Never use them in a client or cross-title test.
package white

import (
	"encoding/json"

	"bge.invalid/engine/game"
	"bge.invalid/engine/gametest"
	"bge.invalid/engine/gametest/internal/evidence"
	"bge.invalid/engine/wire"
)

// Facts returns a detached batch to fold with the title's own Reduce.
func Facts(j gametest.Journal, i int) []game.Fact {
	raw, _ := evidence.Read(j, i)
	var facts []game.Fact
	if json.Unmarshal(raw, &facts) != nil {
		panic("invalid fact batch")
	}
	return facts
}

// Stops returns the boundaries recorded during settlement, in order.
func Stops(j gametest.Journal, i int) []wire.Stop {
	_, raw := evidence.Read(j, i)
	var proof struct{ Stops []wire.Stop }
	if json.Unmarshal(raw, &proof) != nil {
		panic("invalid proof")
	}
	return proof.Stops
}
