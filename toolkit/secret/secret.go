// Package secret holds independently disclosable parts of private game state.
// Only trusted rules code supplies seat bindings, keys, and disclosure policy.
// Build views and redact events from Observe or Lookup at emission time.
// Never retain a Store as an event or serialize it as a projection.
//
// Pass tx.Boundary as the live boundary for Read and Reveal. Propagate a
// stop before emitting anything derived from the hidden operation. Emit
// typed private facts for the exact parts and audiences selected. In Reduce,
// use Put or Reveal with a pure checker for the recorded disclosure, never
// the live transaction. See recovery_test.go. Embed Store.Encode output as
// json.RawMessage in private state. Direct JSON omits all private fields.
package secret

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"sort"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/im"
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

// Only these three wire scalar kinds can enter a private checkpoint.
type field struct {
	name   string
	kind   byte
	number int64
	text   string
	flag   bool
}
type record struct {
	key      Key
	fields   im.Vec[field]
	audience im.Set[wire.ID]
}

// Store is immutable. Its zero value is empty. Keep one per independent
// collection. Use Encode and Decode for private snapshots. Reduce private
// facts with Put and Reveal (verify the recorded stop on replay).
type Store struct{ records im.Vec[record] }

func compare(a, b Key) int {
	return cmp.Or(cmp.Compare(a.Owner, b.Owner), cmp.Compare(a.ID, b.ID))
}
func (s Store) find(key Key) (int, bool) {
	return sort.Find(s.records.Len(), func(i int) int { return compare(key, s.records.At(i).key) })
}

// Put creates or replaces a part privately. A prior disclosure applies only
// to the old value. All accepted signed integers are stored as int64.
func (s Store) Put(key Key, fields wire.Fields) (Store, error) {
	if !wire.ValidID(key.Owner) || !wire.ValidID(key.ID) || !wire.ValidFields(fields) {
		return s, errors.New("invalid private part")
	}
	r, err := makeRecord(key, fields, im.SetOf(key.Owner))
	if err != nil {
		return s, err
	}
	i, ok := s.find(key)
	if ok {
		s.records = s.records.Set(i, r)
	} else {
		s.records = s.records.Insert(i, r)
	}
	return s, nil
}

// Keep live and checkpoint-restored scalar types identical.
func makeRecord(key Key, fields wire.Fields, audience im.Set[wire.ID]) (record, error) {
	values := make([]field, 0, len(fields))
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		f := field{name: name, kind: 'i'}
		switch v := fields[name].(type) {
		case int:
			f.number = int64(v)
		case int8:
			f.number = int64(v)
		case int16:
			f.number = int64(v)
		case int32:
			f.number = int64(v)
		case int64:
			f.number = v
		case string:
			f.kind, f.text = 's', v
		case bool:
			f.kind, f.flag = 'b', v
		default:
			return record{}, errors.New("invalid private field")
		}
		values = append(values, f)
	}
	return record{key, im.VecFrom(values), audience}, nil
}

func (r record) copyPart() Part {
	values := make(wire.Fields, r.fields.Len())
	for _, f := range r.fields.All() {
		switch f.kind {
		case 's':
			values[f.name] = f.text
		case 'b':
			values[f.name] = f.flag
		case 'i':
			values[f.name] = f.number
		}
	}
	return Part{r.key, values}
}

// Lookup returns the same zero result for an absent or unauthorized key.
func (s Store) Lookup(seat wire.ID, key Key) (Part, bool) {
	i, ok := s.find(key)
	if !ok || !s.records.At(i).audience.Has(seat) {
		return Part{}, false
	}
	return s.records.At(i).copyPart(), true
}

// Observe returns only authorized parts, ordered by owner then ID. Even
// allocation capacity is independent of the number of hidden parts.
func (s Store) Observe(seat wire.ID) []Part {
	out := []Part{}
	for _, r := range s.records.All() {
		if r.audience.Has(seat) {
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
	return s.records.At(i).copyPart(), true, nil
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
	next := s
	for _, g := range selectParts() {
		i, ok := next.find(g.Key)
		if !ok || len(g.To) == 0 {
			return s, errors.New("invalid disclosure")
		}
		r := next.records.At(i)
		for _, seat := range g.To {
			if !wire.ValidID(seat) {
				return s, errors.New("invalid disclosure")
			}
			r.audience = r.audience.With(seat)
		}
		next.records = next.records.Set(i, r)
	}
	return next, nil
}
