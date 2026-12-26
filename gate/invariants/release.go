//go:build !bge_test

package invariants

import (
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/play"
)

func recovery(gate.Adapter, uint64, []play.Event, []string) []evidence.Row {
	return []evidence.Row{{Kind: "unavailable", Label: "crash"}}
}
