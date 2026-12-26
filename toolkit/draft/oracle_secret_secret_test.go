// Frozen dbf2424d toolkit/secret/secret.go for differential tests.
// Only package linkage and colliding names changed.
package draft_test

import (
	"cmp"
	"errors"
	"maps"
	"slices"

	"bge.invalid/engine/kernel/wire"
)

// Boundary aborts preview with a stop, or records the crossing on an isolated
// commit candidate and returns nil. Propagate errors without continuing.
type Boundary func(wire.Stop) error

// Cross fails closed if the caller has no boundary or no initiating rule.
func (b Boundary) Cross(reason wire.Reason, refs wire.Refs) error {
	if b == nil || (reason != "hidden" && reason != "other-seat") || len(refs) == 0 {
		return errors.New("invalid decision boundary")
	}
	for i, ref := range refs {
		if !wire.ValidRef(ref) || slices.Contains(refs[:i], ref) {
			return errors.New("invalid decision boundary")
		}
	}
	return b(wire.Stop{Reason: reason, RuleRef: slices.Clone(refs)})
}

// Key names a part within its owner's private namespace. Use a separate key
// for each independently revealable item, including individual plan elements.
type Key struct {
	Owner wire.ID
	ID    wire.ID
}

// Part is a detached value. Audience membership is itself private.
type Part struct {
	Key    Key
	Fields wire.Fields
}

type record struct {
	part     Part
	audience []wire.ID
}

// Store is immutable. Its zero value is empty. Keep one per independent
// collection. Use Encode and decodeStore for private snapshots. Reduce private
// facts with Put and Reveal (verify the recorded stop on replay).
type Store struct{ records []record }

func (s Store) find(key Key) (int, bool) {
	return slices.BinarySearchFunc(s.records, key, func(r record, k Key) int {
		return cmp.Or(cmp.Compare(r.part.Key.Owner, k.Owner), cmp.Compare(r.part.Key.ID, k.ID))
	})
}

// Put creates or replaces a part privately. A prior disclosure applies only
// to the old value. All accepted signed integers are stored as int64.
func (s Store) Put(key Key, fields wire.Fields) (Store, error) {
	if !wire.ValidID(key.Owner) || !wire.ValidID(key.ID) || !wire.ValidFields(fields) {
		return s, errors.New("invalid private part")
	}
	// Keep live and checkpoint-restored scalar types identical.
	values := make(wire.Fields, len(fields))
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		switch v := fields[name].(type) {
		case int:
			values[name] = int64(v)
		case int8:
			values[name] = int64(v)
		case int16:
			values[name] = int64(v)
		case int32:
			values[name] = int64(v)
		case int64, string, bool:
			values[name] = v
		default:
			return s, errors.New("invalid private field")
		}
	}
	r := record{Part{key, values}, []wire.ID{key.Owner}}
	i, ok := s.find(key)
	if ok {
		s.records = slices.Clone(s.records)
		s.records[i] = r
	} else {
		s.records = slices.Insert(slices.Clip(s.records), i, r)
	}
	return s, nil
}

func (r record) copyPart() Part {
	return Part{r.part.Key, maps.Clone(r.part.Fields)}
}

// Lookup returns the same zero result for an absent or unauthorized key.
func (s Store) Lookup(seat wire.ID, key Key) (Part, bool) {
	i, ok := s.find(key)
	if !ok || !slices.Contains(s.records[i].audience, seat) {
		return Part{}, false
	}
	return s.records[i].copyPart(), true
}

// Observe returns only authorized parts, ordered by owner then ID. Even
// allocation capacity is independent of the number of hidden parts.
func (s Store) Observe(seat wire.ID) []Part {
	out := []Part{}
	for _, r := range s.records {
		if slices.Contains(r.audience, seat) {
			out = append(out, r.copyPart())
		}
	}
	return out
}

// Read is a formal settlement read. Stop even on an empty collection or
// absent key. For the acting seat's known information use Lookup instead.
func (s Store) Read(b Boundary, refs wire.Refs, key Key) (Part, bool, error) {
	if err := b.Cross("hidden", refs); err != nil {
		return Part{}, false, err
	}
	i, ok := s.find(key)
	if !ok {
		return Part{}, false, nil
	}
	return s.records[i].copyPart(), true, nil
}

// Grant adds recipients for exactly one part.
type Grant struct {
	Key Key
	To  []wire.ID
}

// Reveal crosses once before computing even the size of the disclosure.
// Validate public prerequisites in the game first. The callback runs only
// in settlement. Missing keys and malformed grants are candidate faults.
// On any failure the entire original store is returned.
func (s Store) Reveal(b Boundary, refs wire.Refs, selectParts func() []Grant) (Store, error) {
	if selectParts == nil {
		return s, errors.New("missing disclosure policy")
	}
	if err := b.Cross("hidden", refs); err != nil {
		return s, err
	}
	next := Store{slices.Clone(s.records)}
	for _, g := range selectParts() {
		i, ok := next.find(g.Key)
		if !ok || len(g.To) == 0 {
			return s, errors.New("invalid disclosure")
		}
		r := &next.records[i]
		for _, seat := range g.To {
			if !wire.ValidID(seat) {
				return s, errors.New("invalid disclosure")
			}
			j, found := slices.BinarySearch(r.audience, seat)
			if !found {
				r.audience = slices.Insert(slices.Clip(r.audience), j, seat)
			}
		}
	}
	return next, nil
}
