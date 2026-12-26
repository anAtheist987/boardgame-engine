package exec

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func FuzzFrozenJSON(f *testing.F) {
	for _, input := range []string{
		"", "null", " false", "false ", "true", "[]", "{}", "1 2", "[1,]",
		"0", "-0", "01", "1.5", "1e2", "1E+2", "-1e-2", "999999999999999999999",
		"9007199254740991", "-9007199254740991", "9007199254740992", "-9007199254740992",
		"{\"\":1,\"\":2}", "{\"x\":1,\"\\u0078\":2}", "{\"b\":1,\"a\":2}",
		"{\"b\":{\"a\":0},\"b\":null}", "{\"a\":[{\"x\":1},{\"x\":false}],\"b\":true}",
		"{\"quote\":\"\\\"\\\\\"}", "{\"a\":\"\\ud800\"}", "\"\xff\"", "\"\\u000a\"",
		"[\"<>&: ,{}[]\",null,true,false,0,-23]", "{\"\":{},\"é\":[],\"♥\":true}",
		strings.Repeat("[", 65) + strings.Repeat("]", 65),
	} {
		f.Add([]byte(input))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		want, err := wire.CanonicalJSON(b)
		if plainCanonical(b) && (err != nil || !bytes.Equal(want, b)) {
			t.Fatal("invalid fast path")
		}
		got, gotErr := freezeJSON(b)
		if (gotErr != nil) != (err != nil) || !bytes.Equal(got, want) {
			t.Fatal("wire mismatch")
		}
		if len(b) > 0 {
			// Go's fuzz input is read-only.
			input := bytes.Clone(b)
			frozen, _ := freezeJSON(input)
			input[0] ^= 1
			if !bytes.Equal(frozen, want) {
				t.Fatal("provider retained frozen bytes")
			}
		}
	})
}

func TestStepComparison(t *testing.T) {
	a := Step{Seq: 1, UndoFloor: 1, Facts: []byte("[]"), Random: []byte("[]"), Issued: []byte("{}"),
		Projections: []byte("{\"a\":[-9007199254740991,9007199254740991],\"b\":{}}")}
	if !plainCanonical(a.Projections) {
		t.Fatal("full range of wire integers should be supported")
	}
	before := canonical(&a)
	b := a
	b.Projections = []byte(" { \"b\":{},\"a\":[-9007199254740991,9007199254740991] }")
	if !sameStep(a, a) || !sameStep(a, b) || !bytes.Equal(before, canonical(&a)) {
		t.Fatal("equivalent projections or input mutation")
	}
	b.Projections = []byte("{\"a\":[-9007199254740991,9007199254740990],\"b\":{}}")
	if sameStep(a, b) {
		t.Fatal("missed one-unit divergence")
	}
	for _, raw := range []string{"-0", "{\"k\":1,\"k\":2}", "null null", "[9007199254740992]"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("identical invalid raw inputs escaped validation")
				}
			}()
			b.Issued = json.RawMessage(raw)
			sameStep(b, b)
		}()
	}
}

func TestSeatBytes(t *testing.T) {
	views := map[string]projection{}
	for _, s := range []string{"z", "A.2", "A"} {
		p := projection{Data: wire.ViewData{Controls: []wire.Control{{Kind: "undo"}},
			View: wire.View{Panels: []wire.Panel{{ID: "n", Widget: "summary", Props: wire.Fields{"label": "a\nb\"", "count": int64(wire.MaxInt)}}}}}}
		if _, err := p.batch(projection{}, 0, false, nil); err != nil {
			t.Fatal(err)
		}
		views[s] = p
	}
	before := canonical(views)
	got := encodeViews(views)
	if !bytes.Equal(got, before) {
		t.Fatal("seat order, escaping, or revision mismatch")
	}
	clear(got)
	if !bytes.Equal(encodeViews(views), before) {
		t.Fatal("returned step aliases a seat cache")
	}
	old := views["A"]
	old.encoded = nil // restored projection
	next := views["z"]
	events, err := next.batch(old, 1, true, nil)
	if err != nil || len(events) != 1 || events[0].Kind != "ack" || !bytes.Equal(next.encoded, canonical(next)) {
		t.Fatal("missing cache or rebased writer controls")
	}
}

// Compare the replay check with its full canonical reference on the same
// synthetic projections. Keep separate raw buffers, as in actual recovery.
func BenchmarkStepComparison(b *testing.B) {
	views := map[string]projection{}
	for _, seat := range []string{"A", "B", "C", "D", "E", "F"} {
		var v wire.View
		for i := range 48 {
			v.Tracks = append(v.Tracks, wire.Track{ID: "t" + strconv.Itoa(i), Value: int64(i), Max: wire.MaxInt})
		}
		views[seat] = projection{Data: wire.ViewData{View: v, Privacy: "uncertified"}}
	}
	a := &Step{Seq: 1, UndoFloor: 1, Facts: []byte("[]"), Random: []byte("[]"), Issued: []byte("{}"), Projections: canonical(views)}
	other := *a
	other.Projections = bytes.Clone(a.Projections)
	b.Run("full", func(b *testing.B) {
		for b.Loop() {
			if !bytes.Equal(canonical(a), canonical(&other)) {
				b.Fatal("reference mismatch")
			}
		}
	})
	b.Run("replay", func(b *testing.B) {
		for b.Loop() {
			if !sameStep(*a, other) {
				b.Fatal("replay mismatch")
			}
		}
	})
}
