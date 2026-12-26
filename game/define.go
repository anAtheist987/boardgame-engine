package game

import (
	"errors"
	"slices"

	"bge.invalid/engine/wire"
)

// Spec supplies the rules of a game. Pick Grammar for checked actions or
// supply Expand and check the submitted action yourself in Apply.
// Pick Turn for a single public actor, or supply both Decisions and Status.
// Declare the allowed Shapes (none by default) or supply Allow. Select a
// snapshot codec explicitly, even for plain data. All callbacks must be pure
// apart from transaction operations and safe to share between matches.
// Field checks must not close over mutable policy. Use OneOf for a list.
type Spec[S any] struct {
	Setup   func(*Tx[S], wire.Config) error
	Grammar *Grammar[S]
	Expand  func(S, string, string, string, wire.Path, *string) (wire.ActionNode, error)
	Apply   func(*Tx[S], string, string, wire.Action) error
	Reduce  func(S, Fact) (S, error)
	Observe func(S, string) (wire.View, error)
	Redact  func(Fact, string) (*wire.VisibleEvent, error)

	Turn      func(S) (*Turn, error)
	Decisions func(S, string) ([]Decision, error)
	Status    func(S, string) (Status, error)

	Shapes []Shape
	Allow  func(string, string, wire.Fields) bool
	Codec  Codec[S]
}

// Turn describes one ordered prompt. A nil turn means the game has ended.
// Actor and Where are public. Only Actor receives the decision. WaitForSelf
// also lists Actor in their own WaitingOn. Use Decisions and Status instead
// for windows, multiple prompts, private timing, Shared or Amend. The host
// validates Actor against the match roster before publishing any step.
type Turn struct {
	Actor       wire.ID
	Where       []wire.ID
	Decision    Decision
	WaitForSelf bool
}

// Define checks the declaration at registration. It never projects a state
// or a fact on the author's behalf.
func Define[S any](s Spec[S]) (Provider[S], error) {
	switch {
	case s.Setup == nil || s.Apply == nil || s.Reduce == nil:
		return nil, errors.New("game: require Setup, Apply and Reduce")
	case (s.Grammar == nil) == (s.Expand == nil):
		return nil, errors.New("game: choose Grammar or Expand")
	case s.Grammar != nil && (s.Grammar.Next == nil || s.Grammar.Order != "" && !wire.ValidID(s.Grammar.Order)):
		return nil, errors.New("game: invalid grammar")
	case s.Observe == nil || s.Redact == nil:
		return nil, errors.New("game: require explicit Observe and Redact")
	case s.Codec.Encode == nil || s.Codec.Decode == nil:
		return nil, errors.New("game: select a complete snapshot codec")
	case s.Turn != nil && (s.Decisions != nil || s.Status != nil):
		return nil, errors.New("game: Turn conflicts with Decisions or Status")
	case s.Turn == nil && (s.Decisions == nil || s.Status == nil):
		return nil, errors.New("game: require Turn or both Decisions and Status")
	case s.Allow != nil && s.Shapes != nil:
		return nil, errors.New("game: choose Shapes or Allow")
	}
	if s.Grammar != nil {
		g, act := *s.Grammar, s.Apply
		s.Expand, s.Grammar = g.expand, nil
		s.Apply = func(tx *Tx[S], seat, key string, a wire.Action) error {
			if err := g.Validate(tx.Read(), seat, key, a); err != nil {
				return err
			}
			return act(tx, seat, key, a)
		}
	}
	if s.Turn != nil {
		s.Status, s.Decisions = ordered(s.Turn)
	}
	if s.Allow == nil {
		allow, err := compileShapes(s.Shapes)
		if err != nil {
			return nil, err
		}
		s.Allow, s.Shapes = allow, nil
	}
	return &defined[S]{s}, nil
}

func ordered[S any](turn func(S) (*Turn, error)) (func(S, string) (Status, error), func(S, string) ([]Decision, error)) {
	status := func(s S, seat string) (Status, error) {
		t, err := checkedTurn(turn, s)
		if err != nil {
			return Status{}, err
		}
		if t == nil {
			return Status{Terminal: true}, nil
		}
		st := Status{Where: t.Where}
		if seat != t.Actor || t.WaitForSelf {
			st.WaitingOn = []wire.ID{t.Actor}
		}
		return st, nil
	}
	decisions := func(s S, seat string) ([]Decision, error) {
		t, err := checkedTurn(turn, s)
		if err != nil || t == nil || seat != t.Actor {
			return nil, err
		}
		d := t.Decision
		if d.Window != nil || d.Join != "" && d.Join != "ordered" {
			return nil, errors.New("game: Turn requires a single ordered prompt")
		}
		d.Join = "ordered"
		return []Decision{d}, nil
	}
	return status, decisions
}

// Keep the adapter private. Only Provider methods cross the kernel boundary.
type defined[S any] struct{ spec Spec[S] }

func (d *defined[S]) Setup(tx *Tx[S], c wire.Config) error { return d.spec.Setup(tx, c) }
func (d *defined[S]) Decisions(s S, seat string) ([]Decision, error) {
	return d.spec.Decisions(s, seat)
}
func (d *defined[S]) Expand(s S, seat, key, basis string, path wire.Path, cursor *string) (wire.ActionNode, error) {
	return d.spec.Expand(s, seat, key, basis, path, cursor)
}
func (d *defined[S]) Apply(tx *Tx[S], seat, key string, a wire.Action) error {
	return d.spec.Apply(tx, seat, key, a)
}
func (d *defined[S]) Reduce(s S, f Fact) (S, error) { return d.spec.Reduce(s, f) }
func (d *defined[S]) Observe(s S, seat string) (wire.View, error) {
	return d.spec.Observe(s, seat)
}
func (d *defined[S]) Status(s S, seat string) (Status, error) { return d.spec.Status(s, seat) }
func (d *defined[S]) Redact(f Fact, seat string) (*wire.VisibleEvent, error) {
	return d.spec.Redact(f, seat)
}
func (d *defined[S]) Allow(ns, kind string, f wire.Fields) bool {
	return d.spec.Allow(ns, kind, f)
}
func (d *defined[S]) Encode(s S) ([]byte, error) { return d.spec.Codec.Encode(s) }
func (d *defined[S]) Decode(b []byte) (S, error) { return d.spec.Codec.Decode(b) }

// OneOf copies a closed set of permitted strings into an immutable predicate.
func OneOf(values ...string) func(wire.Scalar) bool {
	allowed := slices.Clone(values)
	return func(x wire.Scalar) bool {
		s, ok := x.(string)
		return ok && slices.Contains(allowed, s)
	}
}
