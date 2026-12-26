//go:build bge_test

package exec

import (
	"bytes"
	"errors"
	"slices"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

// TestSample reports completion and whether the canonical private state
// changed. An independent view or later disclosure must witness the change.
type TestSample struct {
	Resampled, AlternativesExist, WitnessedChange bool
	ChangedPartitions                             []string
}

// TestResample operates under the host lock on a disposable clone only.
// The host reapplies the sample at the same verified frontier on replay.
func TestResample(engine Engine, observer string, seed [32]byte) (out TestSample, err error) {
	defer func() {
		if recover() != nil {
			out, err = TestSample{}, errors.New("PROVIDER_FAULT")
		}
	}()
	e, ok := engine.(interface {
		testResample(string, [32]byte) (TestSample, error)
	})
	if !ok {
		return TestSample{}, errors.New("UNSUPPORTED")
	}
	return e.testResample(observer, seed)
}

func (e *engine[S]) testResample(observer string, seed [32]byte) (TestSample, error) {
	at := callback{"TestResample", observer}
	defer func() {
		if v := recover(); v != nil {
			e.record(at, "", v)
			panic(v)
		}
	}()
	sampler, ok := e.game.(interface {
		TestResample(S, string, [32]byte) (S, []string, error)
	})
	if !ok {
		return TestSample{}, errors.New("UNSUPPORTED")
	}
	require(e.head.Seq > 0 && slices.Contains(e.seats, observer), "invalid resample anchor or observer")
	// A lossy codec must not count as a change made by the sampler.
	current := e.load(e.head.State)
	require(bytes.Equal(e.head.State, e.save(current)), "anchor codec drift")
	next, labels, err := sampler.TestResample(current, observer, seed)
	checked(err)
	require(kernel.UniqueIDs(labels), "invalid partition labels")
	labels = slices.Clone(labels)
	state := e.save(next)
	require(bytes.Equal(state, e.save(e.load(state))), "sample codec drift")
	changed := !bytes.Equal(state, e.head.State)
	require(changed == (len(labels) > 0), "sample labels disagree with changed bytes")

	c := candidate[S]{engine: e}
	x, live := c.inspect(state)
	require(x.serial == e.head.Serial && same(x.shared, e.shared), "sample changed serial or shared context")
	books := make(map[string]Issuer, len(e.seats))
	views := make(map[string]projection, len(e.seats))
	for _, seat := range e.seats {
		at.seat = seat
		ds := x.decisions[seat]
		book := e.head.Books[seat]
		if seat == observer || !changed {
			require(same(ds, e.decisions[seat]), "sample changed protected decisions")
		} else {
			// A different hand may bind a different private context to the
			// same pending prompt. Never consume or allocate a basis here.
			require(len(ds) == len(book.Open), "sample changed decision count")
			book.Open = slices.Clone(book.Open)
			for i, d := range ds {
				require(same(d.Window, e.decisions[seat][i].Window), "sample changed window")
				book.Open[i].Context = d.Context
			}
		}
		fresh, err := book.Refresh(ds, "", false)
		checked(err)
		require(same(fresh, book), "sample changed issued prompts")
		books[seat] = fresh

		rows := e.rows[seat]
		controls := e.history.controls(rows[len(rows)-1].Offset)
		undo := slices.ContainsFunc(controls, func(c wire.Control) bool { return c.Kind == "undo" })
		p, err := project(x.observations[seat], fresh, e.seats, e.privacy, x.terminal, undo, e.allow)
		checked(err)
		p.controls(rows.Rev())
		require(same(p.Data.Controls, controls), "sample changed controls")
		if seat == observer || !changed {
			require(same(p, e.views[seat]), "sample changed protected projection")
		}
		views[seat] = p
	}
	if changed {
		// Publish only after every seat passed. The journal, undo stack,
		// seat progress, seed and draw counter remain at the anchor.
		e.head.State, e.head.Books = state, books
		e.live = live
		e.views, e.shared, e.decisions = views, x.shared, x.decisions
	}
	return TestSample{
		Resampled: true, AlternativesExist: changed, WitnessedChange: changed,
		ChangedPartitions: labels,
	}, nil
}
