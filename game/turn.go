//go:build !bge_test

package game

func checkedTurn[S any](next func(S) (*Turn, error), s S) (*Turn, error) {
	return next(s)
}
