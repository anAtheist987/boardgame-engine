package kernel

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

// Window tracks a single join, with members in game-defined order. An
// ordered answer closes this window. The next head is a separate choice
// by the rules and can be the same seat again.
type Window struct {
	Join    wire.Join
	Members []wire.ID
	Passed  []wire.ID
	Winner  wire.ID
	Sealed  []wire.ID
}

// OpenWindow validates the join type and the ordered seat list.
func OpenWindow(join wire.Join, members []wire.ID) (Window, error) {
	if (join != "ordered" && join != "any" && join != "all") || !UniqueIDs(members) {
		return Window{}, errors.New("invalid window")
	}
	return Window{Join: join, Members: slices.Clone(members)}, nil
}

// UniqueIDs checks an ordered set of wire IDs.
func UniqueIDs(ids []wire.ID) bool {
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] || !wire.ValidID(id) {
			return false
		}
		seen[id] = true
	}
	return true
}

// Seals follow the game's member order. Passes follow receipt order.
func (w Window) Valid() bool {
	if !UniqueIDs(w.Members) || w.Winner != "" || w.Join != "any" && len(w.Passed) > 0 || w.Join != "all" && len(w.Sealed) > 0 || !UniqueIDs(w.Passed) {
		return false
	}
	for _, s := range w.Passed {
		if !slices.Contains(w.Members, s) {
			return false
		}
	}
	members := w.Members
	for _, s := range w.Sealed {
		i := slices.Index(members, s)
		if i < 0 {
			return false
		}
		members = members[i+1:]
	}
	return w.Join == "ordered" || w.Join == "any" || w.Join == "all"
}

// Eligible is empty for closed windows, including empty groups at entry.
func (w Window) Eligible() []wire.ID {
	var seats []wire.ID
	if w.Winner == "" {
		for _, s := range w.Members {
			if !slices.Contains(w.Passed, s) && !slices.Contains(w.Sealed, s) {
				seats = append(seats, s)
				if w.Join == "ordered" {
					break
				}
			}
		}
	}
	return seats
}

// Answer operates on a detached value. Call only after validation, and for
// all joins only after crossing the independent seal preview boundary.
func (w Window) Answer(seat wire.ID, pass bool) (Window, error) {
	if !w.Valid() || !slices.Contains(w.Eligible(), seat) || pass && w.Join != "any" {
		return Window{}, errors.New("ineligible answer")
	}
	switch {
	case pass:
		w.Passed = append(slices.Clone(w.Passed), seat)
	case w.Join == "all":
		// Preserve game order even if the final contribution arrived first.
		sealed := w.Sealed
		w.Sealed = nil
		for _, s := range w.Members {
			if s == seat || slices.Contains(sealed, s) {
				w.Sealed = append(w.Sealed, s)
			}
		}
	default:
		w.Winner = seat
	}
	return w, nil
}

// Decision is a private description of one currently answerable prompt.
// Context binds decision-relevant facts (including costs and own draft).
// It must be stable across unrelated writes and never appears on the wire.
type Decision struct {
	Key, Context string
	Join         wire.Join
	Tags         []wire.Tag
	RuleRef      wire.Refs
	Window       *Window
}

type Issued struct {
	Key, Context string
	Prompt       wire.Prompt
}

// Issuer is replay metadata for one seat. Max stores the last version for
// each local ID. Versions are contiguous starting at one, so this also
// distinguishes exact expired pairs from guesses, without an entry per edit.
type Issuer struct {
	Seat    wire.ID
	Ordinal int
	Max     []wire.Pos
	Open    []Issued
}

// Basis returns the seat-local token for a prompt.
func Basis(p wire.Prompt) string { return p.ID + "@" + strconv.FormatInt(p.Ver, 10) }

func (b Issuer) id(i int) string {
	id := "p" + strconv.Itoa(i+1)
	if b.Ordinal > 0 {
		id += "." + strconv.Itoa(b.Ordinal+1)
	}
	return id
}

// ValidDecision checks one offer independently of its group.
func ValidDecision(d Decision) bool {
	if d.Key == "" || d.Context == "" || !ValidRefs(d.RuleRef) ||
		len(d.Tags) == 0 || !UniqueIDs(d.Tags) || (d.Join != "all" && d.Join != "ordered" && d.Join != "any") {
		return false
	}
	for _, tag := range d.Tags {
		if tag != "mechanical" && tag != "operational" && tag != "strategic" && !(tag == "forced" && len(d.Tags) == 1) {
			return false
		}
	}
	return true
}

// Refresh derives a candidate from the confirmed issuer. Ordinal is the
// immutable zero-based seat index. Use fresh on undo. Suspended prompts
// must be omitted and receive new IDs if they become actionable again.
func (b Issuer) Refresh(active []Decision, consumed string, fresh bool) (Issuer, error) {
	if !wire.ValidID(b.Seat) || b.Ordinal < 0 {
		return Issuer{}, errors.New("invalid issuer")
	}
	next := Issuer{Seat: b.Seat, Ordinal: b.Ordinal, Max: slices.Clone(b.Max)}
	keys := map[string]bool{}
	for _, d := range active {
		if !ValidDecision(d) || keys[d.Key] {
			return Issuer{}, errors.New("invalid decision")
		}
		keys[d.Key] = true
		p := wire.Prompt{Seat: b.Seat, Join: d.Join, Tags: slices.Clone(d.Tags), RuleRef: slices.Clone(d.RuleRef)}
		for _, old := range b.Open {
			if fresh || old.Key != d.Key {
				continue
			}
			prev := old.Prompt
			i, ok := b.index(prev.ID)
			if !ok || prev.Ver < 1 || b.Max[i] != prev.Ver || prev.Seat != b.Seat {
				return Issuer{}, errors.New("invalid issuance history")
			}
			p.ID, p.Ver = prev.ID, prev.Ver
			if Basis(prev) == consumed || old.Context != d.Context || p.Join != prev.Join ||
				!slices.Equal(p.Tags, prev.Tags) || !slices.Equal(p.RuleRef, prev.RuleRef) {
				if p.Ver >= wire.MaxInt {
					return Issuer{}, errors.New("version exhausted")
				}
				p.Ver++
				next.Max[i] = p.Ver
			}
			break
		}
		if p.ID == "" {
			p.ID, p.Ver = b.id(len(next.Max)), 1
			next.Max = append(next.Max, 1)
		}
		next.Open = append(next.Open, Issued{d.Key, d.Context, p})
	}
	return next, nil
}

func (b Issuer) index(id string) (int, bool) {
	n, _, _ := strings.Cut(strings.TrimPrefix(id, "p"), ".")
	i, err := strconv.Atoi(n)
	return i - 1, err == nil && i >= 1 && i <= len(b.Max) && b.id(i-1) == id
}

// Lookup returns an open prompt or a wire rejection code. Only inspect
// the issuer of the authorized seat, never another seat's history.
func (b Issuer) Lookup(token string) (Issued, string) {
	if !wire.ValidBasis(token) {
		return Issued{}, "USAGE"
	}
	for _, d := range b.Open {
		if Basis(d.Prompt) == token {
			return d, ""
		}
	}
	id, n, _ := strings.Cut(token, "@")
	v, _ := strconv.ParseInt(n, 10, 64)
	if i, ok := b.index(id); ok && v <= b.Max[i] {
		return Issued{}, "STALE_BASIS"
	}
	return Issued{}, "NOT_YOURS"
}
