package wire

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func refDigest(v any) (string, error) {
	b, err := refCanonical(v)
	return digestBytes(b, err)
}

func reflectDigest(v any) (string, error) {
	return digestBytes(CanonTestReflect(v))
}

func digestBytes(b []byte, err error) (string, error) {
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:]), nil
}

func largeResponse() Response {
	var view View
	owner := "A"
	for i := range 256 {
		id := "id" + strconv.Itoa(i)
		view.Entities = append(view.Entities, Entity{ID: id, At: "zone", Kind: "marker", Owner: &owner, Facets: Fields{"x": i, "label": "piece"}})
		view.Tracks = append(view.Tracks, Track{ID: id, Value: int64(i), Max: 256})
	}
	return Response{V: 1, OK: true, Rev: 12, Data: ViewData{View: view, Privacy: "certified"}}
}

// Deliberately private, non-wire types. Use a structured state to isolate
// the cost of encoding it from the cost of embedding frozen bytes.
func syntheticFrontier() any {
	type row struct {
		ID, Kind, Group, Status string
		Index, Value            int
		Tags                    []string `json:"tags,omitzero"`
	}
	type state struct {
		Rows   []row
		Counts [8]int
		Next   *string `json:"next,omitempty"`
	}
	var s state
	for i := range 160 {
		s.Rows = append(s.Rows, row{"id" + strconv.Itoa(i), "item", "alpha", "active", i, 1, []string{"tag"}})
	}
	return struct {
		Seq, Floor               int64
		Counter, Serial, History string
		State                    state
		Amended                  bool
		Books                    map[string][]row
		Back                     []json.RawMessage
	}{Seq: 45, Counter: "24", Serial: "3", State: s, Books: map[string][]row{"A": s.Rows[:3], "B": s.Rows[3:6]}}
}

func raw100K(sorted bool) json.RawMessage {
	row := `{"count":123,"name":"item","ok":true},`
	if !sorted {
		row = `{"ok":true,"count":123,"name":"item"},`
	}
	body := strings.Repeat(row, (100000-4)/len(row))
	return json.RawMessage(`[` + body + `"` + strings.Repeat("x", 100000-len(body)-4) + `"]`)
}

func BenchmarkCanon(b *testing.B) {
	for _, tc := range []struct {
		name string
		v    any
	}{
		{"Response", largeResponse()},
		{"Frontier", syntheticFrontier()},
		{"Raw", raw100K(true)},
		{"Unsorted", raw100K(false)},
	} {
		want, err := refCanonical(tc.v)
		if err != nil {
			b.Fatal(err)
		}
		got, err := Canonical(tc.v)
		if err != nil || !bytes.Equal(got, want) {
			b.Fatal("fixture changed")
		}
		for _, impl := range []struct {
			name   string
			encode func(any) ([]byte, error)
			digest func(any) (string, error)
		}{
			{"Before", refCanonical, refDigest},
			{"Reflect", CanonTestReflect, reflectDigest},
			{"After", Canonical, Digest},
		} {
			b.Run(tc.name+"/Encode/"+impl.name, func(b *testing.B) {
				b.SetBytes(int64(len(want)))
				b.ReportAllocs()
				for b.Loop() {
					if _, err := impl.encode(tc.v); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run(tc.name+"/Digest/"+impl.name, func(b *testing.B) {
				b.SetBytes(int64(len(want)))
				b.ReportAllocs()
				for b.Loop() {
					if _, err := impl.digest(tc.v); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func BenchmarkCanonCopy(b *testing.B) {
	src := raw100K(true)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		bytes.Clone(src)
	}
}
