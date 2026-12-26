package im

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
)

// Box copies, even for []byte, so the representation is always an array.
// No callback (including a pointer-receiver codec) gets a backing address.
func marshalArray[T any](s []T) ([]byte, error) {
	a := make([]any, len(s))
	for i, v := range s {
		a[i] = v
	}
	return json.Marshal(a)
}

func array[T any](raw []byte) ([]T, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return nil, errors.New("im: expected array")
	}
	var a []T
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, err
	}
	return a, nil
}

func (v Vec[T]) MarshalJSON() ([]byte, error) { return marshalArray(v.Slice()) }
func (v *Vec[T]) UnmarshalJSON(raw []byte) error {
	a, err := array[T](raw)
	if err == nil {
		*v = VecFrom(a)
	}
	return err
}
func (s Set[K]) MarshalJSON() ([]byte, error) { return marshalArray(s.keys) }
func (s *Set[K]) UnmarshalJSON(raw []byte) error {
	a, err := array[K](raw)
	if err == nil {
		*s = SetFrom(a)
	}
	return err
}
func (m Map[K, V]) MarshalJSON() ([]byte, error) {
	a := make([][2]any, m.Len())
	for i, p := range m.entries {
		a[i] = [2]any{p.Key, p.Value}
	}
	return json.Marshal(a)
}
func (m *Map[K, V]) UnmarshalJSON(raw []byte) error {
	rows, err := array[[]json.RawMessage](raw)
	if err != nil {
		return err
	}
	entries := make([]Pair[K, V], 0, len(rows))
	for i, row := range rows {
		if len(row) != 2 {
			return errors.New("im: expected key/value pair")
		}
		var p Pair[K, V]
		if err := json.Unmarshal(row[0], &p.Key); err != nil {
			return err
		}
		if i > 0 && cmp.Compare(entries[i-1].Key, p.Key) >= 0 {
			return errors.New("im: keys must increase")
		}
		if err := json.Unmarshal(row[1], &p.Value); err != nil {
			return err
		}
		entries = append(entries, p)
	}
	*m = Map[K, V]{entries}
	return nil
}
func (o Opt[T]) MarshalJSON() ([]byte, error) {
	if !o.ok {
		return []byte("null"), nil
	}
	return json.Marshal(o.value)
}
func (o *Opt[T]) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		*o = None[T]()
		return nil
	}
	var x T
	if err := json.Unmarshal(raw, &x); err != nil {
		return err
	}
	*o = Some(x)
	return nil
}
