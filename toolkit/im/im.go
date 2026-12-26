// Package im provides persistent values for game state. The zero values are
// empty. Updates leave every previous version intact. Elements are copied by
// value, so check the entire state with ProofOf before sharing it. Equal uses
// Go == on comparable elements and may panic for non-comparable elements.
// Ordered keys must be strings or integers in game state.
//
// Costs for n entries, assuming constant-time comparisons and callbacks:
//   - Len, At, Sub and all Opt operations are O(1).
//   - VecOf, VecFrom, Slice, Pairs, Keys, Index, All (full iteration), Equal,
//     Insert and Delete are O(n).
//   - Vec.Set and Append copy O(n/64) page headers, at most 64 existing
//     elements and any appended elements. A deeper tree could reduce header
//     copying without changing semantics.
//   - Map and Set lookups are O(log n), updates O(n), construction O(n log n).
//     Updates currently copy a slice. Path copying can improve these bounds
//     without changing semantics.
//   - JSON codecs visit each element once, plus sorting for Set input.
//     Map JSON is an ascending array of [key,value] pairs so integer keys
//     retain their type and order. Vec and Set use arrays even for bytes.
//     Opt uses null for absence, so use an explicit tag for nullable payloads.
//
// CanonicalValue exposes the same shapes to wire.Canonical without passing
// through JSON text. Decode into fresh containers and check canonical
// re-encoding before accepting a snapshot.
package im

import (
	"cmp"
	"iter"
	"maps"
	"slices"
)

// Pair is a detached entry in a Map snapshot.
type Pair[K cmp.Ordered, V any] struct {
	Key   K
	Value V
}

// Map iterates in ascending key order.
type Map[K cmp.Ordered, V any] struct{ entries []Pair[K, V] }

func MapFrom[K cmp.Ordered, V any](m map[K]V) Map[K, V] {
	entries := make([]Pair[K, V], 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		entries = append(entries, Pair[K, V]{k, m[k]})
	}
	return Map[K, V]{entries}
}
func (m Map[K, V]) Len() int { return len(m.entries) }
func (m Map[K, V]) find(k K) (int, bool) {
	return slices.BinarySearchFunc(m.entries, k, func(p Pair[K, V], k K) int { return cmp.Compare(p.Key, k) })
}
func (m Map[K, V]) Get(k K) (V, bool) {
	i, ok := m.find(k)
	if !ok {
		var zero V
		return zero, false
	}
	return m.entries[i].Value, true
}
func (m Map[K, V]) Has(k K) bool { _, ok := m.find(k); return ok }
func (m Map[K, V]) Put(k K, v V) Map[K, V] {
	i, ok := m.find(k)
	p := Pair[K, V]{k, v}
	if ok {
		m.entries = m.Pairs()
		m.entries[i] = p
	} else {
		m.entries = slices.Insert(slices.Clip(m.entries), i, p)
	}
	return m
}
func (m Map[K, V]) Delete(k K) Map[K, V] {
	if i, ok := m.find(k); ok {
		m.entries = slices.Delete(m.Pairs(), i, i+1)
	}
	return m
}
func (m Map[K, V]) All() iter.Seq2[K, V] {
	return func(yield func(K, V) bool) {
		for _, p := range m.entries {
			if !yield(p.Key, p.Value) {
				return
			}
		}
	}
}
func (m Map[K, V]) Keys() Vec[K] {
	keys := make([]K, m.Len())
	for i, p := range m.entries {
		keys[i] = p.Key
	}
	return owned(keys)
}
func (m Map[K, V]) Pairs() []Pair[K, V] { return append([]Pair[K, V]{}, m.entries...) }
func (m Map[K, V]) Equal(n Map[K, V]) bool {
	return slices.EqualFunc(m.entries, n.entries, func(a, b Pair[K, V]) bool { return a.Key == b.Key && any(a.Value) == any(b.Value) })
}

// Set iterates in ascending order.
type Set[K cmp.Ordered] struct{ keys []K }

func SetOf[K cmp.Ordered](ks ...K) Set[K] { return SetFrom(ks) }
func SetFrom[K cmp.Ordered](s []K) Set[K] {
	keys := slices.Clone(s)
	slices.Sort(keys)
	return Set[K]{slices.Compact(keys)}
}
func (s Set[K]) Len() int     { return len(s.keys) }
func (s Set[K]) Has(k K) bool { _, ok := slices.BinarySearch(s.keys, k); return ok }
func (s Set[K]) With(k K) Set[K] {
	if i, ok := slices.BinarySearch(s.keys, k); !ok {
		s.keys = slices.Insert(slices.Clip(s.keys), i, k)
	}
	return s
}
func (s Set[K]) Without(k K) Set[K] {
	if i, ok := slices.BinarySearch(s.keys, k); ok {
		s.keys = slices.Delete(s.Slice(), i, i+1)
	}
	return s
}
func (s Set[K]) Slice() []K          { return append([]K{}, s.keys...) }
func (s Set[K]) All() iter.Seq[K]    { return slices.Values(s.keys) }
func (s Set[K]) Equal(t Set[K]) bool { return slices.Equal(s.keys, t.keys) }

// Opt distinguishes a present zero value from absence.
type Opt[T any] struct {
	value T
	ok    bool
}

func Some[T any](v T) Opt[T]    { return Opt[T]{v, true} }
func None[T any]() Opt[T]       { return Opt[T]{} }
func (o Opt[T]) Get() (T, bool) { return o.value, o.ok }
func (o Opt[T]) Or(fallback T) T {
	if o.ok {
		return o.value
	}
	return fallback
}
func (o Opt[T]) Equal(p Opt[T]) bool { return o.ok == p.ok && (!o.ok || any(o.value) == any(p.value)) }
