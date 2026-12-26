package draft_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/draft"
)

type disclosure struct {
	Part string
	To   []string
}

type draftTx struct {
	sheet   draft.Sheet
	window  exec.Window
	preview bool
	stops   []wire.Stop
	facts   []exec.Fact
	joins   int
}

func (tx *draftTx) Boundary(stop wire.Stop) error {
	tx.stops = append(tx.stops, stop)
	if tx.preview {
		return errors.New("preview stopped")
	}
	return nil
}
func (tx *draftTx) Join(pass bool) (exec.Window, error) {
	tx.joins++
	if err := tx.Boundary(wire.Stop{Reason: "other-seat", RuleRef: rules().RuleRef}); err != nil {
		return exec.Window{}, err
	}
	return tx.window.Answer("A", pass)
}
func (tx *draftTx) Emit(f exec.Fact) error {
	next, err := fold(tx.sheet, f)
	if err != nil {
		return err
	}
	tx.sheet = next
	tx.facts = append(tx.facts, f)
	return nil
}

// Pure fact reduction. The disclosure checker verifies the recorded reason
// and citation locally. It cannot draw, emit, broadcast, or touch the live tx.
func fold(s draft.Sheet, f exec.Fact) (draft.Sheet, error) {
	bad := errors.New("invalid fact")
	if f.Ver != 1 || !reflect.DeepEqual(f.RuleRef, rules().RuleRef) {
		return s, bad
	}
	decode := func(dst any) bool {
		if json.Unmarshal(f.Body, dst) != nil {
			return false
		}
		data, err := wire.Canonical(dst)
		return err == nil && bytes.Equal(data, f.Body)
	}
	switch f.Kind {
	case "edited":
		var e edited
		if !decode(&e) || !reflect.DeepEqual(f.Audience, []string{"A"}) || e.Change.Sealed != (e.Window != nil) {
			return s, bad
		}
		if e.Window != nil && (e.Window.Join != "all" || len(e.Window.Eligible()) != 0) {
			return s, bad
		}
		return s.Reduce(e.Change)
	case "released":
		var e disclosure
		if !decode(&e) || !reflect.DeepEqual(f.Audience, e.To) {
			return s, bad
		}
		return s.Reveal(func(stop wire.Stop) error {
			if stop.Reason != "hidden" || !reflect.DeepEqual(stop.RuleRef, f.RuleRef) {
				return bad
			}
			return nil
		}, f.RuleRef, e.Part, e.To)
	}
	return s, bad
}

func TestCheckedFactsAtEveryFrontier(t *testing.T) {
	start, err := draft.New("A", "p@1")
	if err != nil {
		t.Fatal(err)
	}
	w, err := exec.Open("all", []string{"A"})
	if err != nil {
		t.Fatal(err)
	}
	tx := &draftTx{sheet: start, window: w}
	checkpoint := func(s draft.Sheet) []byte {
		data, err := s.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	states := [][]byte{checkpoint(start)}
	for _, a := range []wire.Action{bid("retired", 2), op("remove", "retired"), order("first", "private"), bid("fresh", 4), op("seal", "")} {
		if a.Kind == "draft.seal" {
			for _, members := range [][]string{{"A"}, {"A", "B"}} {
				window, err := exec.Open("all", members)
				if err != nil {
					t.Fatal(err)
				}
				preview := &draftTx{sheet: tx.sheet, window: window, preview: true}
				if emitEdit(preview, preview.sheet, "A", a, rules()) == nil || preview.joins != 1 || len(preview.facts) != 0 || len(preview.stops) != 1 || preview.stops[0].Reason != "other-seat" {
					t.Fatal("preview reached readiness")
				}
			}
		}
		if err := emitEdit(tx, tx.sheet, "A", a, rules()); err != nil {
			t.Fatal(err)
		}
		states = append(states, checkpoint(tx.sheet))
	}
	if tx.joins != 1 || len(tx.stops) != 1 {
		t.Fatal("seal crossing")
	}
	for _, part := range []string{"bid", "orders"} {
		if err := tx.Boundary(wire.Stop{Reason: "hidden", RuleRef: rules().RuleRef}); err != nil {
			t.Fatal(err)
		}
		recipients := []string{"B"}
		raw, err := wire.Canonical(disclosure{part, recipients})
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Emit(exec.Fact{Kind: "released", Ver: 1, RuleRef: rules().RuleRef, Audience: recipients, Body: raw}); err != nil {
			t.Fatal(err)
		}
		states = append(states, checkpoint(tx.sheet))
	}
	raw, err := wire.Canonical(tx.facts)
	var facts []exec.Fact
	if err != nil || json.Unmarshal(raw, &facts) != nil || len(facts) != 7 {
		t.Fatal("journal")
	}
	for i, state := range states {
		s, e := draft.Decode(state)
		if e != nil || !bytes.Equal(checkpoint(s), state) {
			t.Fatalf("restore %d: %v", i, e)
		}
		if i == 2 {
			_, r, e := s.Check("A", "p@3", bid("retired", 1), rules(), tx.Boundary)
			if e != nil || r == nil || r.Code != "ILLEGAL_DRAFT" {
				t.Fatal("retired ID reused")
			}
		}
		if (len(s.ObservePart("B", "bid")) > 0) != (i >= 6) || (len(s.ObservePart("B", "orders")) > 0) != (i == 7) {
			t.Fatal("audience changed on restore")
		}
		for j := i; j < len(facts); j++ {
			s, e = fold(s, facts[j])
			if e != nil || !bytes.Equal(checkpoint(s), states[j+1]) {
				t.Fatalf("divergence from %d at %d", i, j)
			}
		}
	}
	if len(tx.stops) != 3 || len(tx.facts) != 7 {
		t.Fatal("live effects on recovery")
	}
}

func TestRejectInvalidDraftState(t *testing.T) {
	s, _ := draft.New("A", "p@1")
	s = apply(t, s, "A", bid("id", 2))
	raw, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{`"v":1`, `"v":2`}, {`"p@2"`, `"p@1"`}, {`"used":["id"]`, `"used":[]`},
		{`"published":false`, `"published":true`}, {`"part":"bid"`, `"part":"!"`},
		{`"owner":"A"`, `"owner":"A","owner":"A"`},
	} {
		bad := bytes.Replace(raw, []byte(pair[0]), []byte(pair[1]), -1)
		if bytes.Equal(bad, raw) {
			t.Fatal("no mutation")
		}
		if _, e := draft.Decode(bad); e == nil {
			t.Fatal("bad checkpoint accepted")
		}
	}
	for _, change := range []draft.Change{
		{}, {Owner: "A", Basis: "p@1", Sealed: true}, {Owner: "B", Basis: "p@2", Sealed: true},
		{Owner: "A", Basis: "p@2", Sealed: true, Removed: "id"}, {Owner: "A", Basis: "p@2", Removed: "missing"},
		{Owner: "A", Basis: "p@2", Added: &draft.Item{ID: "id", Part: "bid", Slots: wire.Path{}}},
	} {
		if out, e := s.Reduce(change); e == nil || !reflect.DeepEqual(out, s) {
			t.Fatal("bad fact accepted")
		}
	}
}
