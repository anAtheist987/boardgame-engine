package exec

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

// Compare against the original canon-v1 struct codec and publication hash,
// including byte order, escapes, nil collections and all accepted scalars.
func TestHistoryCanonicalCompatibility(t *testing.T) {
	h := frontier{State: []byte(`{"Log":[],"field":"value"}`), Books: map[string]Issuer{"Z": {}, "A": {}, "Log": {}}}
	event := wire.VisibleEvent{
		Kind: "item", Source: "referee", RuleRef: wire.Refs{"T:rules@1#a", "T:rules#b"},
		Fields: wire.Fields{
			"empty": "", "unicode": "\u03b1\u2028\u2029<&>", "escapes": "\x00\b\t\n\r\x1f\\\"",
			"fake": `"},{}],"Match":"m"}`, "yes": true, "no": false,
			"negative": int64(-wire.MaxInt), "positive": int64(wire.MaxInt),
			"zero": int(0), "small": int8(-2), "medium": int16(256), "large": int32(-123456),
		},
	}
	batches := []batch{
		{Events: map[string][]wire.VisibleEvent{"A": {notice("created")}, "Log": {notice("created")}, "Z": {notice("created")}},
			Controls: map[string][]wire.Control{"A": nil, "Log": {}, "Z": nil}},
		{Events: map[string][]wire.VisibleEvent{"A": {event}, "Log": {event}, "Z": {event, notice("changed")}},
			Controls: map[string][]wire.Control{"A": nil, "Log": {}, "Z": nil}},
		{Events: map[string][]wire.VisibleEvent{"Z": {event, notice("changed")}},
			Controls: map[string][]wire.Control{"Z": {{Kind: "undo", Basis: "ctl.undo@3"}, {Kind: "amend", Basis: "ctl.amend@3"}}}},
	}
	type originalCheckpoint struct {
		Match      string
		FrontierID string
		Head       frontier
		Log        []batch
	}
	var live archive
	var link historyChain
	rows := map[string]Progress{}
	for _, b := range batches {
		h.Seq++
		want, err := wire.Digest(struct {
			Previous string
			Batch    batch
		}{h.History, b})
		raw := string(canonical(b))
		link.extend(raw)
		if err != nil || want != string(link.previous) {
			t.Fatal("changed chain", h.Seq)
		}
		h.History = want
		r := historyReader(raw)
		pos := r.batch(h.Books, nil, nil)
		if len(r) != 0 {
			t.Fatal("unread live bytes")
		}
		live.add(raw, pos, rows, h.Seq)
	}
	cp := checkpoint{Match: "m", FrontierID: "frontier", Head: h}
	old := canonical(originalCheckpoint{cp.Match, cp.FrontierID, h, batches})
	if !bytes.Equal(old, cp.encode(live)) {
		t.Fatal("changed checkpoint encoding")
	}
	got := checkpoint{Match: cp.Match, FrontierID: cp.FrontierID}
	history := got.readHead(old)
	restoredRows := map[string]Progress{}
	recovered, last := got.readHistory(history, restoredRows)
	if !bytes.Equal(old, got.encode(recovered)) || !same(last, batches[len(batches)-1].Events) || !same(rows, restoredRows) {
		t.Fatal("changed history after restore")
	}
	for _, a := range []archive{live, recovered} {
		rebuilt := originalCheckpoint{got.Match, got.FrontierID, got.Head, nil}
		for range batches {
			rebuilt.Log = append(rebuilt.Log, batch{Events: map[string][]wire.VisibleEvent{}, Controls: map[string][]wire.Control{}})
		}
		for _, seat := range []string{"A", "Log", "Z"} {
			for i, row := range rows[seat] {
				b := rebuilt.Log[row.Seq-1]
				b.Controls[seat] = a.controls(row.Offset)
				b.Events[seat] = a.events(row.Offset)
				if row.Events-rows[seat][:i].Count() != int64(len(b.Events[seat])) {
					t.Fatal("changed event count", seat, row.Seq)
				}
			}
		}
		if !bytes.Equal(old, canonical(rebuilt)) {
			t.Fatal("decoded rows disagree with original struct codec")
		}
	}
}

// Give the parser a matching digest even for noncanonical bytes. This
// isolates the syntax checks from ordinary history-chain corruption tests.
func TestHistoryRequiresCanonicalRows(t *testing.T) {
	const row = `{"Controls":{"A":[]},"Events":{"A":[{"fields":{"a":0,"b":"x"},"kind":"move","ruleRef":["T:rules#1"],"source":"engine"}]}}`
	read := func(raw string) (err error) {
		defer recovery(&err)
		// The last batch is always valid. Give the unread first batch
		// a correct chain link even when it violates the row grammar.
		hash := sha256.Sum256([]byte(`{"Batch":` + raw + `,"Previous":""}`))
		hash = sha256.Sum256([]byte(fmt.Sprintf(`{"Batch":%s,"Previous":"sha256:%x"}`, row, hash)))
		cp := checkpoint{Match: "m", Head: frontier{
			Books: map[string]Issuer{"A": {}, "B": {}}, Seq: 2, History: fmt.Sprintf("sha256:%x", hash),
		}}
		cp.readHistory(historyReader(raw+","+row+`],"Match":"m"}`), map[string]Progress{})
		return nil
	}
	if err := read(row); err != nil {
		t.Fatal("valid control:", err)
	}
	// A matching prefix of the first array cannot hide a malformed second
	// array, even when the entire batch has a matching digest.
	_, list, _ := strings.Cut(row, `"Events":{"A":`)
	list = strings.TrimSuffix(list, "}}")
	both := func(second string) string {
		return `{"Controls":{"A":[],"B":[]},"Events":{"A":` + list + `,"B":` + second + `}}`
	}
	if read(both(list)) != nil || read(both(strings.Replace(list, "engine", "enginX", 1))) == nil ||
		read(both(list[:len(list)-1]+",null]")) == nil || read(both(list+" ")) == nil {
		t.Fatal("incorrect repeated row validation")
	}
	for _, bad := range []string{
		`"b":"x","a":0`, `"a":0,"a":0`, `"a":-0`, `"a":01`, `"a":+1`, `"a":1e2`,
		`"a":-9007199254740992`, `"a":"\u0061"`, `"a":"\t"`, `"a":"\ud800"`,
		`"a":null`, `"a":[]`, `"a":{}`, `"a": 0`, `"\u0061":0`, "\"a\":\"\xff\"",
	} {
		if read(strings.Replace(row, `"a":0,"b":"x"`, bad, 1)) == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, bad := range []string{`"B":[]`, `"A":[],"B":[]`, `"A":[],"A":[]`, `"A":null`, `"A":[],`,
		`"A":[{"basis":"ctl.undo@01","kind":"undo"}]`, `"A":[{"basis":"ctl.undo@1","kind":"!"}]`} {
		if read(strings.Replace(row, `"A":[]`, bad, 1)) == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, pair := range [][2]string{
		{`"move"`, `"!move"`}, {`"T:rules#1"`, `"no-ref"`}, {`"engine"`, `"player"`},
		{`"A"`, `"foreign"`}, {`"Events":{"A"`, `"Events":{"B"`},
	} {
		if read(strings.ReplaceAll(row, pair[0], pair[1])) == nil {
			t.Fatalf("accepted %q", pair[1])
		}
	}
	for _, bad := range []string{
		`{"Controls":{"A":[]},"Events":{"A":[]}}`,
		`{"Controls":{"A":[]},"Events":{}}`,
		`{"Controls":{},"Events":{}}`,
	} {
		if read(bad) == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
