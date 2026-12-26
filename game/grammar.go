package game

import (
	"errors"

	"bge.invalid/engine/kernel/actiontree"
	"bge.invalid/engine/wire"
)

// Grammar describes a decision once. Next receives the authorized state,
// seat, decision key and a detached, slot-checked path. Return a kind enum
// first, then another slot, (nil,nil) at a leaf, or a cited denial for a
// cross-slot constraint. Discrete options must always be extendible.
// Only use public or that seat's own information. Apply still owns explicit
// boundaries before settlement reads a secret, draws or hands off play.
//
// Order versions the ordering used by stateless cursors. Deny optionally
// specializes a rule rejection. It cannot turn a fault into a rule denial
// or accept a path. Never echo private data in it.
type Grammar[S any] struct {
	Next  func(S, string, string, wire.Path) (*actiontree.Branch, *wire.Reject)
	Order wire.ID
	Deny  func(S, PathError) error
}

type PathError struct {
	Seat, Key string
	Path      wire.Path
	Expanding bool
	Reject    *wire.Reject
}

func (g Grammar[S]) tree(s S, seat, key, basis string) actiontree.Tree {
	return actiontree.Tree{Seat: seat, Basis: basis, Order: g.Order, Next: func(path wire.Path) (*actiontree.Branch, *wire.Reject) {
		return g.Next(s, seat, key, path)
	}}
}

func (g Grammar[S]) denied(s S, issue PathError) error {
	r := issue.Reject
	if !wire.ValidID(r.Code) || wire.ExitCode(r.Code) != wire.ExitRejected || !ValidRefs(r.RuleRef) {
		return errors.New("game: invalid action grammar")
	}
	if g.Deny != nil {
		if err := g.Deny(s, issue); err != nil {
			return err
		}
		return errors.New("game: missing rule denial")
	}
	slot := ""
	if r.Slot != nil {
		slot = *r.Slot
	}
	return Reject(r.Code, slot, r.RuleRef)
}

func (g Grammar[S]) expand(s S, seat, key, basis string, prefix wire.Path, cursor *string) (wire.ActionNode, error) {
	tree := g.tree(s, seat, key, basis)
	n, r := tree.Expand(seat, basis, prefix, cursor)
	if r == nil {
		return n, nil
	}
	// A complete action has no slot to blame. Never infer completeness
	// from a rejected prefix alone, especially after a range.
	if r.Code == "ILLEGAL_PATH" && len(prefix) > 0 && len(prefix[0].IDs) == 1 {
		a := wire.Action{Kind: prefix[0].IDs[0], Path: prefix}
		if tree.Validate(seat, basis, a) == nil {
			r = &wire.Reject{Code: "ACTION_COMPLETE", RuleRef: r.RuleRef}
		}
	}
	return wire.ActionNode{}, g.denied(s, PathError{seat, key, prefix, true, r})
}

// Validate checks a complete path for an already authorized decision.
// The host resolves the submitted basis before Apply. Tx.Read supplies that
// exact snapshot. No cursor is issued or consumed by Validate, so the local
// tree binding is opaque and independent of the author's decision key.
func (g Grammar[S]) Validate(s S, seat, key string, a wire.Action) error {
	const binding = "p1@1"
	if r := g.tree(s, seat, key, binding).Validate(seat, binding, a); r != nil {
		return g.denied(s, PathError{seat, key, a.Path, false, r})
	}
	return nil
}
