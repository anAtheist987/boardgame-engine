//go:build bge_test

package plugin

import (
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

// GatePartition binds a sampler label and a planted token to its owner.
// Both label and token must be unique within a setup.
type GatePartition struct{ Owner, Label, Token string }

// GateMarkers applies only to privacy probes. Load must open a fresh
// marked twin of the ordinary factory with identical version pins.
type GateMarkers struct {
	Partitions []GatePartition
	Load       func(root string) (exec.Factory, error)
}

// Select by configuration, since a gate can run a single setup in isolation.
type gatePrivacy = func(wire.Config) (GateMarkers, error)
type gateDisclosures = func(wire.Config) []string
