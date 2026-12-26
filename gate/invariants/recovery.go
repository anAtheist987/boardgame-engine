// Package invariants extends wire capture with abrupt storage failures.
package invariants

import (
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/conformance"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/play"
)

func Capture(a gate.Adapter, index int, n uint64) evidence.Unit {
	return CaptureCommand(a, index, n)
}

// CaptureCommand specifies the subcommand path used when re-executing
// the tagged binary as a crash child.
func CaptureCommand(a gate.Adapter, index int, n uint64, prefix ...string) evidence.Unit {
	u, events := conformance.Capture(a, index, n)
	var writes []play.Event
	for _, e := range events {
		if e.Step != nil {
			writes = append(writes, e)
		}
		if len(writes) == 2 {
			break
		}
	}
	if len(writes) == 2 {
		u.Rows = append(u.Rows, recovery(a, n, writes, prefix)...)
	}
	return u
}
