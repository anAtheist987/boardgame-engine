// Package scope joins an independently approved inventory to a catalog
// identity. It has no imports from game code.
package scope

import (
	"slices"

	"bge.invalid/engine/wire"
)

type Entry struct {
	ID    string
	Modes []string
	// Setups restricts admission to the listed configuration digests. The
	// original v1 inventory restricts only titles and modes.
	Setups []string
}
type Inventory []Entry

// Catalog supplies the independent wire identity and inventory for a plan.
// Native inventories always use the exact ID, including when reading JSON.
type Catalog interface {
	Resolve(game string) (string, Inventory)
}

func (inv Inventory) Resolve(game string) (string, Inventory) { return game, inv }

// Allows requires an unambiguous, exact saved ID and wire identity.
func (inv Inventory) Allows(game, wireGame, mode string, setups []string) bool {
	if !wire.ValidID(game) || game != wireGame {
		return false
	}
	seen := false
	for _, e := range inv {
		if e.ID != wireGame {
			continue
		}
		if seen || !slices.Contains(e.Modes, mode) {
			return false
		}
		seen = true
		if len(e.Setups) > 0 {
			for _, d := range setups {
				if !slices.Contains(e.Setups, d) {
					return false
				}
			}
		}
	}
	return seen
}
