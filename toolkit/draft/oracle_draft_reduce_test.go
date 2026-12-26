// Frozen dbf2424d toolkit/draft/reduce.go for differential tests.
// Only package linkage and colliding names changed.
package draft_test

import (
	"errors"
	"slices"

	"bge.invalid/engine/kernel/wire"
)

// Change is the private result of Check. Exactly one operation is present.
// Include it inside a versioned game fact. Never accept it from a client.
type Change struct {
	Owner   wire.ID `json:"owner"`
	Basis   string  `json:"basis"`
	Added   *Item   `json:"added,omitempty"`
	Removed wire.ID `json:"removed,omitempty"`
	Sealed  bool    `json:"sealed,omitempty"`
}

func validItem(row Item) bool {
	return wire.ValidID(row.ID) && wire.ValidID(row.Part) && row.Slots != nil && validSlots(row.Slots)
}

// Reduce folds a validated change into private state without running rules,
// replaying a command, or contacting a transaction. The enclosing game
// validates fact provenance, version, citations, and game-specific payloads.
func (s Sheet) Reduce(c Change) (Sheet, error) {
	bad := errors.New("invalid draft fact")
	if c.Owner == "" || s.owner != c.Owner || s.basis() != c.Basis || s.sealed {
		return s, bad
	}
	if c.Sealed {
		if c.Added != nil || c.Removed != "" {
			return s, bad
		}
		return s.freeze()
	}
	if s.version == wire.MaxInt {
		return s, bad
	}
	if c.Added != nil {
		row := *c.Added
		if c.Removed != "" || !validItem(row) || slices.Contains(s.used, row.ID) {
			return s, bad
		}
		row.Slots = clonePath(row.Slots)
		s.used = append(slices.Clip(s.used), row.ID)
		s.items = append(slices.Clip(s.items), row)
	} else {
		i := slices.IndexFunc(s.items, func(row Item) bool { return row.ID == c.Removed })
		if i < 0 {
			return s, bad
		}
		s.items = slices.Delete(slices.Clone(s.items), i, i+1)
	}
	s.version++
	return s, nil
}

func (s Sheet) freeze() (Sheet, error) {
	// Only the partition names are visible to the audience store.
	var parts Store
	for _, row := range s.items {
		key := Key{Owner: s.owner, ID: row.Part}
		if _, ok := parts.Lookup(s.owner, key); ok {
			continue
		}
		next, err := parts.Put(key, wire.Fields{})
		if err != nil {
			return s, err
		}
		parts = next
	}
	s.parts = parts
	s.sealed = true
	return s, nil
}
