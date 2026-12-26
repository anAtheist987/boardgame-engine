// Package actiontree validates and expands a seat's lazy action prefixes.
package actiontree

import (
	"slices"
	"strings"
	"unicode/utf8"

	"bge.invalid/engine/kernel/wire"
)

const PageSize = 32

type Choice struct {
	ID    wire.ID
	Label string
}

// Branch describes one next slot. For discrete choices supply Choices, or
// Count and At for random access in strictly increasing ID order. At must
// return legal choices for every index in [0, Count). Subsets use Choices
// in server order. Integer slots take neither.
type Branch struct {
	Slot    wire.Slot
	Choices []Choice
	Count   int
	At      func(int) Choice
}

// Tree binds one authorized snapshot. Next must be pure. It gets a detached,
// slot-checked prefix. Return (nil,nil) only at a legal leaf. Return a cited
// rejection for a cross-slot violation, including after a ranged step.
// Every discrete choice must be extendible by construction. The helper never
// searches the remaining product for a witness. Order versions cursor ordering.
type Tree struct {
	Seat  wire.ID
	Basis string
	Order wire.ID
	Next  func(wire.Path) (*Branch, *wire.Reject)
}

func (t Tree) check(seat wire.ID, basis string) *wire.Reject {
	if seat != t.Seat || !wire.ValidID(seat) {
		return wire.Failure("NOT_YOURS").Reject
	}
	if !wire.ValidBasis(t.Basis) || t.Next == nil || (t.Order != "" && !wire.ValidID(t.Order)) {
		return fault()
	}
	if basis != t.Basis {
		id, _, _ := strings.Cut(t.Basis, "@")
		if !wire.ValidBasis(basis) || !strings.HasPrefix(basis, id+"@") {
			return wire.Failure("NOT_YOURS").Reject
		}
		return wire.Failure("STALE_BASIS").Reject
	}
	return nil
}

func fault() *wire.Reject { return wire.Failure("PROVIDER_FAULT").Reject }

func invalid(slot wire.Slot) *wire.Reject {
	return &wire.Reject{Code: "ILLEGAL_PATH", RuleRef: slices.Clone(slot.RuleRef), Slot: &slot.Name, Message: "Choose a legal continuation.", Fix: []string{}}
}

func copyInt(n *int64) *int64 {
	if n == nil {
		return nil
	}
	x := *n
	return &x
}

func copyPath(path wire.Path) wire.Path {
	out := make(wire.Path, len(path))
	for i, s := range path {
		out[i] = wire.Step{Name: s.Name, IDs: slices.Clone(s.IDs), Number: copyInt(s.Number)}
	}
	return out
}

func (t Tree) next(path wire.Path) (*Branch, *wire.Reject) {
	b, r := t.Next(copyPath(path))
	if r != nil {
		return nil, r
	}
	if b == nil {
		if len(path) == 0 {
			return nil, fault()
		}
		return nil, nil
	}
	n := *b
	s := &n.Slot
	if !wire.ValidID(s.Name) || len(s.RuleRef) == 0 || (len(path) == 0 && (s.Name != "kind" || s.Kind != "enum")) {
		return nil, fault()
	}
	for i, ref := range s.RuleRef {
		if !wire.ValidRef(ref) || slices.Contains(s.RuleRef[:i], ref) {
			return nil, fault()
		}
	}
	s.RuleRef = slices.Clone(s.RuleRef)
	s.Min, s.Max, s.Step = copyInt(s.Min), copyInt(s.Max), copyInt(s.Step)
	if s.Kind == "int" || s.Kind == "subset" {
		if s.Min == nil || s.Max == nil || *s.Min < -wire.MaxInt || *s.Max > wire.MaxInt || *s.Min > *s.Max || n.At != nil || n.Count != 0 {
			return nil, fault()
		}
		if s.Kind == "int" {
			if len(n.Choices) != 0 || s.Step == nil || *s.Step < 1 || *s.Step > wire.MaxInt {
				return nil, fault()
			}
			return &n, nil
		}
		if *s.Min < 0 || *s.Max > int64(len(n.Choices)) || s.Step != nil {
			return nil, fault()
		}
	} else {
		if (s.Kind != "enum" && s.Kind != "entity" && s.Kind != "space") || s.Min != nil || s.Max != nil || s.Step != nil {
			return nil, fault()
		}
		if n.At != nil {
			if n.Count <= 0 || int64(n.Count) > wire.MaxInt || len(n.Choices) != 0 {
				return nil, fault()
			}
			return &n, nil
		}
		if len(n.Choices) == 0 || n.Count != 0 {
			return nil, fault()
		}
	}
	n.Choices = slices.Clone(n.Choices)
	seen := make(map[string]bool, len(n.Choices))
	for _, c := range n.Choices {
		if seen[c.ID] || !validChoice(c) {
			return nil, fault()
		}
		seen[c.ID] = true
	}
	if s.Kind != "subset" {
		slices.SortFunc(n.Choices, func(a, b Choice) int { return strings.Compare(a.ID, b.ID) })
	}
	n.Count = len(n.Choices)
	n.At = func(i int) Choice { return n.Choices[i] }
	return &n, nil
}

func validChoice(c Choice) bool { return wire.ValidID(c.ID) && utf8.ValidString(c.Label) }

func (b *Branch) accepts(step wire.Step) bool {
	s := b.Slot
	if step.Name != s.Name {
		return false
	}
	if s.Kind == "int" {
		return step.IDs == nil && step.Number != nil && *step.Number >= *s.Min && *step.Number <= *s.Max && (*step.Number-*s.Min)%*s.Step == 0
	}
	if step.IDs == nil || step.Number != nil {
		return false
	}
	if s.Kind == "subset" {
		if int64(len(step.IDs)) < *s.Min || int64(len(step.IDs)) > *s.Max {
			return false
		}
		// A subsequence of distinct server IDs is necessarily ordered and unique.
		i := 0
		for _, c := range b.Choices {
			if i < len(step.IDs) && step.IDs[i] == c.ID {
				i++
			}
		}
		return i == len(step.IDs)
	}
	if len(step.IDs) != 1 || !wire.ValidID(step.IDs[0]) {
		return false
	}
	lo, hi := 0, b.Count
	for lo < hi {
		m := lo + (hi-lo)/2
		id := b.At(m).ID
		if id == step.IDs[0] {
			return true
		}
		if id < step.IDs[0] {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return false
}

// walk checks one step at a time. An invalid suffix never reaches Next.
func (t Tree) walk(path wire.Path, kind *wire.ID) (*Branch, *wire.Reject) {
	b, r := t.next(nil)
	if r != nil {
		return nil, r
	}
	if kind != nil && (len(path) == 0 || len(path[0].IDs) != 1 || path[0].IDs[0] != *kind) {
		return nil, invalid(b.Slot)
	}
	var last wire.Slot
	for i, step := range path {
		if b == nil {
			return nil, invalid(last)
		}
		if !b.accepts(step) {
			return nil, invalid(b.Slot)
		}
		last = b.Slot
		b, r = t.next(path[:i+1])
		if r != nil {
			return nil, r
		}
	}
	if b == nil && kind == nil {
		return nil, invalid(last)
	}
	if b != nil && kind != nil {
		return nil, invalid(b.Slot)
	}
	return b, nil
}

// Validate accepts only complete legal actions on the same seat and basis.
// Apply wire request validation and prompt authorization before calling.
func (t Tree) Validate(seat wire.ID, basis string, a wire.Action) *wire.Reject {
	if r := t.check(seat, basis); r != nil {
		return r
	}
	_, r := t.walk(a.Path, &a.Kind)
	return r
}
