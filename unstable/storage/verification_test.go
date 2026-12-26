package storage

import (
	"bytes"
	"maps"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

// Recompute both hashes over the literal edited bytes. Re-encoding through
// Canonical here would silently repair the noncanonical inputs under test.
func TestResealedWireMembers(t *testing.T) {
	a, b, _, _ := fixture(t)
	first, err := encode(a, "")
	if err != nil {
		t.Fatal(err)
	}
	b.Result.Next = []string{"braces }{ [ ] : , and spaces", "€"}
	packet, err := encode(b, digest(first))
	if err != nil {
		t.Fatal(err)
	}
	d, _, err := decode(packet)
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(packet), ",")
	if !ok {
		t.Fatal("missing checksum")
	}
	seal := func(req, res string) []byte {
		raw := strings.Replace(rest, string(d.Request), req, 1)
		raw = strings.Replace(raw, d.RequestDigest, digest([]byte(req)), 1)
		raw = strings.Replace(raw, string(d.Result), res, 1)
		return []byte(`{"checksum":"` + digest([]byte("{"+raw)) + `",` + raw + "\n")
	}
	req, res := string(d.Request), string(d.Result)
	if !bytes.Equal(seal(req, res), append(bytes.Clone(packet), '\n')) {
		t.Fatal("reseal changed positive control")
	}
	dir := t.TempDir()
	install := func(q, r string) {
		writeTest(t, dir, "rules.jsonl", bytes.Join([][]byte{first, seal(q, r)}, []byte{'\n'}))
	}
	install(req, res)
	s := openTest(t, dir, hooks())
	checkRetry(t, s, b)
	closeTest(t, s)
	for _, tc := range []struct {
		name, from, to string
		request        bool
	}{
		{"request space", `"cmd":`, `"cmd": `, true},
		{"request nested order", `"ids":["move"],"name":"kind"`, `"name":"kind","ids":["move"]`, true},
		{"request escaped name", `"basis"`, `"\u0062asis"`, true},
		{"request duplicate", `"seat":"A"`, `"seat":"A","seat":"A"`, true},
		{"response tab", `"ok":`, "\"ok\":\t", false},
		{"response nested order", `"entities":[],"panels":[]`, `"panels":[],"entities":[]`, false},
		{"response parent order", `"links":{},"next":["braces }{ [ ] : , and spaces","€"]`, `"next":["braces }{ [ ] : , and spaces","€"],"links":{}`, false},
		{"response escape", "€", `\u20ac`, false},
		{"response integer", `"value":3`, `"value":3e0`, false},
		{"response unknown", `"links":{}`, `"links":{"x":""}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, r := req, res
			if tc.request {
				q = strings.Replace(q, tc.from, tc.to, 1)
			} else {
				r = strings.Replace(r, tc.from, tc.to, 1)
			}
			if q == req && r == res {
				t.Fatal("mutation missed")
			}
			install(q, r)
			if s, err := Open(dir, "m1", hooks()); s != nil || err != ErrStore {
				t.Fatal("accepted altered wire member", err)
			}
		})
	}
}

func TestEventAgreementAndDuplicatePrecedence(t *testing.T) {
	dir := t.TempDir()
	a, b, _, _ := fixture(t)
	s := openTest(t, dir, hooks())
	appendTest(t, s, a)
	e := &b.Step.Batches["A"][0]
	e.Fields = wire.Fields{"min": int64(-wire.MaxInt), "max": int64(wire.MaxInt), "flag": true, "text": "€\n\"\\"}
	e.RuleRef = wire.Refs{"DEMO:rules#1", "DEMO:rules#2"}
	reply := &b.Result.Data.(wire.WriteData).Events[0].Event
	for _, change := range []func(*wire.VisibleEvent){
		func(v *wire.VisibleEvent) { v.Kind = "other" },
		func(v *wire.VisibleEvent) { v.Source = "referee" },
		func(v *wire.VisibleEvent) { v.RuleRef = wire.Refs{e.RuleRef[1], e.RuleRef[0]} },
		func(v *wire.VisibleEvent) {
			v.Fields = maps.Clone(e.Fields)
			v.Fields["flag"] = "true"
		},
	} {
		*reply = *e
		change(reply)
		if err := s.Append(b); err != ErrInvalid {
			t.Fatal("accepted mismatched writer event", err)
		}
	}
	*reply = *e
	appendTest(t, s, b)
	closeTest(t, s)
	s = openTest(t, dir, hooks())
	checkRetry(t, s, b)
	b.Step.Facts = []byte(`[{}]`)
	if err := s.Append(b); err != ErrDuplicate {
		t.Fatal("duplicate lost precedence", err)
	}
	b.Request.Basis = "p1@2"
	if err := s.Append(b); err != ErrIDReuse {
		t.Fatal("ID reuse lost precedence", err)
	}
}
