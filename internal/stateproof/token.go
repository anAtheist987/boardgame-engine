// Package stateproof carries an engine-only decision across the author and
// kernel boundary. It is a leaf, with no knowledge of the proof algorithm.
package stateproof

// Token is bound to the state type. Its zero value requires isolation, even
// if a caller infers the otherwise inaccessible type from a function signature.
type Token[S any] struct {
	_     [0]func(S)
	valid bool
}

// Proven is for the author binder after a successful whole-type proof.
func Proven[S any]() Token[S] { return Token[S]{valid: true} }

func (t Token[S]) Valid() bool { return t.valid }
