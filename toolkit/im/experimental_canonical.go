package im

// Experimental snapshot projection. The engine has not frozen these shapes.
// Match the explicit JSON codecs without handing out a backing address.

// CanonicalValue returns a detached array, including for byte elements.
func (v Vec[T]) CanonicalValue() any { return v.Slice() }

// CanonicalValue returns the distinct keys in ascending order.
func (s Set[K]) CanonicalValue() any { return s.Slice() }

// CanonicalValue preserves key types and ordering in detached pairs.
func (m Map[K, V]) CanonicalValue() any {
	a := make([][2]any, m.Len())
	for i, p := range m.entries {
		a[i] = [2]any{p.Key, p.Value}
	}
	return a
}

// CanonicalValue represents absence as null. Nullable payloads need a tag.
func (o Opt[T]) CanonicalValue() any {
	if !o.ok {
		return nil
	}
	return o.value
}
