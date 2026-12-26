//go:build !bge_test

// Package privacy records differential observations on disposable tagged
// engines. The ordinary build has no resampling entry point.
package privacy

import (
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"errors"
)

func Registered(gate.Adapter) bool { return false }

func Disclosures(gate.Adapter, int) ([]string, bool) { return nil, false }
func Bind(a gate.Adapter, _ int) (gate.Adapter, []evidence.Partition, error) {
	return a, nil, errors.New("privacy: rebuild with bge_test")
}

func Unavailable() evidence.Unit {
	return evidence.Unit{Reason: "unavailable", Rows: []evidence.Row{{Kind: "unavailable", Label: "privacy"}}}
}

func CaptureForReview(gate.Adapter, int, uint64, []evidence.Partition) evidence.Unit {
	return Unavailable()
}

func Capture(gate.Adapter, int, uint64, []evidence.Partition) evidence.Unit { return Unavailable() }
