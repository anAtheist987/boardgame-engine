package game

import (
	"bytes"
	"encoding/json"
	"errors"

	"bge.invalid/engine/wire"
)

// Codec is a matched pair for private, versioned, canonical snapshots.
type Codec[S any] struct {
	Encode func(S) ([]byte, error)
	Decode func([]byte) (S, error)
}

// Plain opts into storing S itself. Supply the version and invariant check.
// Use only fully exported, typed wire data that encoding/json can read back.
// Unexported fields, interface numbers, []byte and custom JSON methods need
// a separate snapshot representation or a custom Codec.
func Plain[S any](check func(S) error) Codec[S] {
	if check == nil {
		return Codec[S]{}
	}
	checked := func(s S) (S, error) { return s, check(s) }
	return Snapshot(checked, func(s S) (S, error) { return s, nil })
}

// Snapshot supplies the canonical bytes and exact round trip for a plain
// snapshot D. Pack must preserve every authoritative value. Unpack must check
// versions and invariants and restore private components. Decode also runs
// pack, rejecting any bytes that don't match the recovered representation.
func Snapshot[S, D any](pack func(S) (D, error), unpack func(D) (S, error)) Codec[S] {
	if pack == nil || unpack == nil {
		return Codec[S]{}
	}
	encode := func(s S) ([]byte, error) {
		d, err := pack(s)
		if err != nil {
			return nil, err
		}
		return wire.Canonical(d)
	}
	decode := func(data []byte) (S, error) {
		var zero S
		var d D
		if err := json.Unmarshal(data, &d); err != nil {
			return zero, err
		}
		s, err := unpack(d)
		if err != nil {
			return zero, err
		}
		b, err := encode(s)
		if err != nil || !bytes.Equal(data, b) {
			return zero, errors.New("game: invalid snapshot")
		}
		return s, nil
	}
	return Codec[S]{Encode: encode, Decode: decode}
}
