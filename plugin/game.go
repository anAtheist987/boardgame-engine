// Package plugin describes the games compiled into an engine binary.
package plugin

import (
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"errors"
)

// Game is one title compiled into a binary.
type Game struct {
	ID string // wire game ID
	// Load builds the factory when a host starts. root is the installation
	// root (parent of bin/), or "" when the binary is not installed. A nil
	// Load or an error leaves the title unregistered (creation answers
	// UNSUPPORTED). Admitted books remain available independently.
	Load  func(root string) (exec.Factory, error)
	Books []string // IDs of offline indexes admitted for lookup
	// GateSetups lists terminating configurations for the optional gate
	// command. No entry means this title has no CLI gate configuration.
	GateSetups []wire.Config
	GateLimits GateLimits
	// Optional schedule in GateSetups order. This is public configuration,
	// independent of any test-only sampling or crash hooks.
	GateSchedule []SeedRange
	// GatePrivacy selects markers for the exact setup in bge_test builds.
	GatePrivacy gatePrivacy `json:"-"`
	// GateDisclosures opts into independent review of conditional
	// partitions. Return extra non-seat labels for the setup (bge_test).
	GateDisclosures gateDisclosures `json:"-"`
}

type GateLimits struct {
	Decisions int // successful decisions per game, at most 2000
	Breadth   int // choices per node
	FastSeeds int // total games per fast gate, default 200
}

// SeedRange assigns First + i*Stride for i in [0, Count) to one setup.
// Creator defaults to the first seat. An explicit creator preserves seat order.
type SeedRange struct {
	First, Count, Stride int
	Creator              string
}

// Resolve loads fresh factories for one host. A loader cannot register a
// different game under its own name. Books are independent of playability.
func Resolve(root string, games ...Game) (factories []exec.Factory, books []string, err error) {
	seen := make(map[string]bool, len(games))
	for _, g := range games {
		if !wire.ValidID(g.ID) || seen[g.ID] {
			return nil, nil, errors.New("invalid or duplicate game ID")
		}
		seen[g.ID] = true
	}
	for _, g := range games {
		for _, book := range g.Books {
			if !wire.ValidID(book) {
				return nil, nil, errors.New("invalid book ID")
			}
		}
		books = append(books, g.Books...)
		if g.Load != nil {
			if f, err := g.Load(root); err == nil {
				if f.Versions.Game != g.ID {
					return nil, nil, errors.New("loaded game ID mismatch")
				}
				factories = append(factories, f)
			}
		}
	}
	return factories, books, nil
}
