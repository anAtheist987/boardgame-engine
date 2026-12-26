package draft

import (
	"errors"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/secret"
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
		if c.Removed != "" || !validItem(row) || s.hasUsed(row.ID) {
			return s, bad
		}
		s.used = s.used.Append(row.ID)
		s.items = s.items.Append(storeRow(row))
	} else {
		i := s.index(c.Removed)
		if i < 0 {
			return s, bad
		}
		s.items = s.items.Delete(i)
	}
	s.version++
	return s, nil
}

func (s Sheet) freeze() (Sheet, error) {
	// Only the partition names are visible to the audience store.
	var parts secret.Store
	for _, row := range s.items.All() {
		key := secret.Key{Owner: s.owner, ID: row.part}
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
