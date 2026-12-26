package game

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"bge.invalid/engine/wire"
)

// CheckCodec is a test helper. Pass the full roster and one batch of
// provider facts per successful write starting at genesis. At every write,
// restore a new twin and continue all previous twins through the remaining
// tape without restoring them again. Compare private projections, prompts,
// root choices and encoded bytes with the never-restored reduction. Use
// short tapes that exercise hidden data after it becomes relevant.
// Host controls such as undo are outside a provider's reduction.
func CheckCodec[S any](p Provider[S], seats []wire.ID, steps ...[]Fact) error {
	if p == nil || len(seats) == 0 || !UniqueIDs(seats) || len(steps) == 0 {
		return errors.New("game: expected provider, roster and fact batches")
	}
	var original S
	var twins []S
	advance := func(s S, fs []Fact) (S, error) {
		for _, f := range fs {
			var err error
			s, err = p.Reduce(s, f)
			if err != nil {
				return s, err
			}
		}
		return s, nil
	}
	for i, fs := range steps {
		if len(fs) == 0 {
			return fmt.Errorf("game: empty batch %d", i)
		}
		var err error
		original, err = advance(original, fs)
		if err != nil {
			return fmt.Errorf("game: original failed at batch %d: %w", i, err)
		}
		raw, err := p.Encode(original)
		if err != nil {
			return fmt.Errorf("game: encode batch %d: %w", i, err)
		}
		raw = slices.Clone(raw)
		restored, err := p.Decode(slices.Clone(raw))
		if err != nil {
			return fmt.Errorf("game: restore batch %d: %w", i, err)
		}
		twins = append(twins, restored)
		for j, s := range twins {
			if i != j {
				s, err = advance(s, fs)
				if err != nil {
					return fmt.Errorf("game: restored at %d, failed at %d: %w", j, i, err)
				}
				twins[j] = s
			}
			got, err := p.Encode(s)
			if err != nil || !bytes.Equal(raw, got) {
				return fmt.Errorf("game: restored at %d, snapshot differs at %d", j, i)
			}
		}
		for _, seat := range seats {
			want, err := codecView(p, original, seat)
			if err != nil {
				return fmt.Errorf("game: original projection at %d for %s: %w", i, seat, err)
			}
			for j, s := range twins {
				got, err := codecView(p, s, seat)
				if err != nil || !bytes.Equal(want, got) {
					return fmt.Errorf("game: restored at %d, projection differs at %d for %s", j, i, seat)
				}
			}
		}
	}
	return nil
}

func codecView[S any](p Provider[S], s S, seat string) ([]byte, error) {
	v, err := p.Observe(s, seat)
	if err != nil {
		return nil, err
	}
	status, err := p.Status(s, seat)
	if err != nil {
		return nil, err
	}
	ds, err := p.Decisions(s, seat)
	if err != nil {
		return nil, err
	}
	parts := []any{v, status, ds}
	for _, d := range ds {
		// No issuer here. Use the same valid, private binding for both probes.
		n, err := p.Expand(s, seat, d.Key, "p1@1", wire.Path{}, nil)
		if err != nil {
			return nil, err
		}
		parts = append(parts, n)
	}
	return wire.Canonical(parts)
}
