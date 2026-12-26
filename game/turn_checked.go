//go:build bge_test

package game

import (
	"bytes"
	"errors"

	"bge.invalid/engine/wire"
)

// Freeze before calling again. The second call could mutate a shared slice.
func checkedTurn[S any](next func(S) (*Turn, error), s S) (*Turn, error) {
	a, err := next(s)
	before, e := wire.Canonical(a)
	b, other := next(s)
	after, f := wire.Canonical(b)
	if e != nil || f != nil || !bytes.Equal(before, after) || (err == nil) != (other == nil) || err != nil && err.Error() != other.Error() {
		return nil, errors.New("game: inconsistent Turn")
	}
	return a, err
}
