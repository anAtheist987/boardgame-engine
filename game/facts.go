package game

import (
	"bytes"
	"errors"
	"slices"

	codec "bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/wire"
)

// FactKind declares one version of a private fact with a typed object body.
// Set Refs for fixed citations. Omit Seen and Show for an internal fact.
// Otherwise name the recipients in Seen and project a separate event for
// each with Show. Returning nil from Show suppresses that seat's event.
//
// Alternatively, use Envelope with Facts and a custom Spec.Redact when
// citations or recipients depend on the pre-state or body.
// Reduce owns transition legality, including any redundant fields in B.
// Callbacks must not mutate their inputs. Use plain, exported fields in B,
// as for Plain snapshots. Dynamic numbers decode as json.Number.
type FactKind[S, B any] struct {
	Kind     wire.ID
	Ver      wire.Pos
	Refs     wire.Refs
	Seen     []wire.ID
	Show     func(B, string) *wire.VisibleEvent
	Envelope func(S, B) (wire.Refs, []wire.ID)
	Reduce   func(S, B) (S, error)
}

func (k FactKind[S, B]) valid() bool {
	if !wire.ValidID(k.Kind) || k.Kind == "kernel.undo" || k.Ver <= 0 || k.Ver > wire.MaxInt || k.Reduce == nil {
		return false
	}
	if k.Envelope != nil {
		return k.Refs == nil && k.Seen == nil && k.Show == nil
	}
	return ValidRefs(k.Refs) && UniqueIDs(k.Seen) && (len(k.Seen) > 0) == (k.Show != nil)
}

// Fact builds a detached canonical envelope, without changing state.
func (k FactKind[S, B]) Fact(s S, b B) (Fact, error) {
	if !k.valid() {
		return Fact{}, errors.New("game: invalid fact declaration")
	}
	raw, err := factBody(b)
	if err != nil {
		return Fact{}, err
	}
	refs, seats, err := k.envelope(s, b)
	if err != nil {
		return Fact{}, err
	}
	return Fact{Kind: k.Kind, Ver: k.Ver, RuleRef: slices.Clone(refs), Audience: seats, Body: raw}, nil
}

func factBody[B any](b B) ([]byte, error) {
	raw, err := wire.Canonical(b)
	if err != nil || len(raw) == 0 || raw[0] != '{' {
		return nil, errors.New("game: expected an object body")
	}
	return raw, nil
}

func (k FactKind[S, B]) envelope(s S, b B) (wire.Refs, []wire.ID, error) {
	refs, seats := k.Refs, k.Seen
	if k.Envelope != nil {
		refs, seats = k.Envelope(s, b)
		if !ValidRefs(refs) || !UniqueIDs(seats) {
			return nil, nil, errors.New("game: invalid fact envelope")
		}
	}
	audience := append([]wire.ID{}, seats...)
	slices.Sort(audience)
	return refs, audience, nil
}

// Emit derives the private envelope at the current state and submits it
// through the normal transaction, including reduction and redaction.
func (k FactKind[S, B]) Emit(tx *Tx[S], body B) error {
	f, err := k.Fact(tx.Read(), body)
	if err != nil {
		return err
	}
	return tx.Emit(f)
}

// Decode verifies the exact body and envelope against the pre-state.
// Transition legality remains the responsibility of Reduce.
func (k FactKind[S, B]) Decode(s S, f Fact) (B, error) {
	var zero B
	if !k.valid() {
		return zero, errors.New("game: invalid fact declaration")
	}
	body, err := k.decodeBody(f)
	if err != nil {
		return zero, err
	}
	refs, seats, err := k.envelope(s, body)
	if err != nil || !slices.Equal(refs, f.RuleRef) || !slices.Equal(seats, f.Audience) {
		return zero, errors.New("game: fact differs from declaration")
	}
	return body, nil
}

func (k FactKind[S, B]) decodeBody(f Fact) (B, error) {
	var zero B
	if f.Kind != k.Kind || f.Ver != k.Ver || f.Audience == nil {
		return zero, errors.New("game: invalid kind, version or audience")
	}
	body, err := codec.DecodeFactBody[B](f.Body)
	if err != nil {
		return zero, errors.New("game: invalid fact body")
	}
	// Compare the original bytes too. Decoding alone would permit duplicates,
	// trailing data, missing fields, case aliases and alternate encodings.
	want, err := factBody(body)
	if err != nil || !bytes.Equal(want, f.Body) {
		return zero, errors.New("game: fact differs from declaration")
	}
	return body, nil
}

func (k FactKind[S, B]) reduce(s S, f Fact) (S, error) {
	body, err := k.Decode(s, f)
	if err != nil {
		return s, err
	}
	next, err := k.Reduce(s, body)
	if err != nil {
		return s, err
	}
	return next, nil
}

// Only fixed envelopes can be checked again without the pre-state.
func (k FactKind[S, B]) redact(f Fact, seat string) (*wire.VisibleEvent, error) {
	if !slices.Equal(k.Refs, f.RuleRef) || !slices.Equal(k.Seen, f.Audience) {
		return nil, errors.New("game: fact differs from declaration")
	}
	body, err := k.decodeBody(f)
	if err != nil || !slices.Contains(k.Seen, seat) {
		return nil, err
	}
	return k.Show(body, seat), nil
}

// FactRule is the common form of FactKind values with different bodies.
type FactRule[S any] interface {
	rule() (string, factRule[S])
}

type factRule[S any] struct {
	reduce func(S, Fact) (S, error)
	redact func(Fact, string) (*wire.VisibleEvent, error)
}

func (k FactKind[S, B]) rule() (string, factRule[S]) {
	if !k.valid() {
		return "", factRule[S]{}
	}
	if k.Envelope != nil {
		return k.Kind, factRule[S]{reduce: k.reduce}
	}
	k.Refs, k.Seen = slices.Clone(k.Refs), slices.Clone(k.Seen)
	slices.Sort(k.Seen)
	return k.Kind, factRule[S]{reduce: k.reduce, redact: k.redact}
}

// Facts builds Spec.Reduce from a closed list of declarations. Missing,
// invalid or duplicate declarations return nil so Define fails at startup.
func Facts[S any](kinds ...FactRule[S]) func(S, Fact) (S, error) {
	return compileFacts(kinds, false).reduce
}

// FactHandlers builds Spec.Reduce and Spec.Redact together for facts with
// fixed Refs and optional Seen and Show. Invalid or duplicate declarations
// and dynamic Envelopes return two nil callbacks so Define fails at startup.
func FactHandlers[S any](kinds ...FactRule[S]) (
	reduce func(S, Fact) (S, error),
	redact func(Fact, string) (*wire.VisibleEvent, error),
) {
	rules := compileFacts(kinds, true)
	return rules.reduce, rules.redact
}

func compileFacts[S any](kinds []FactRule[S], project bool) factRule[S] {
	if len(kinds) == 0 {
		return factRule[S]{}
	}
	index := make(map[string]factRule[S], len(kinds))
	for _, k := range kinds {
		if k == nil {
			return factRule[S]{}
		}
		name, rule := k.rule()
		if rule.reduce == nil || index[name].reduce != nil || project && rule.redact == nil {
			return factRule[S]{}
		}
		index[name] = rule
	}
	var rules factRule[S]
	rules.reduce = func(s S, f Fact) (S, error) {
		reduce := index[f.Kind].reduce
		if reduce == nil {
			return s, errors.New("game: unknown fact kind")
		}
		return reduce(s, f)
	}
	if project {
		rules.redact = func(f Fact, seat string) (*wire.VisibleEvent, error) {
			redact := index[f.Kind].redact
			if redact == nil {
				return nil, errors.New("game: unknown fact kind")
			}
			return redact(f, seat)
		}
	}
	return rules
}
