package paired

import (
	"bytes"
	"compress/gzip"
	"io"
	"reflect"
	"strings"
	"testing"

	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/trace/journal"
)

func auditFixture() (audit, []byte) {
	// Long repeated values, a literal reference lookalike, and a difference
	// beyond the deflate window must survive independently and in order.
	page := strings.Repeat("a<>&\n\\\"\u2028", 8192)
	rows := []evidence.Row{
		{Kind: "pair", Reply: page, B: page, Request: "$ref:0", Seq: 1},
		{Kind: "pair", Reply: page, B: page + "!", Seat: "B", Seq: 2},
		{Kind: "pair", Reply: page, B: page, Label: "ü", Seq: 3},
	}
	return audit{Input: Seed{4, 2}, Walk: evidence.Unit{Rows: []evidence.Row{}},
			Privacy: &evidence.Unit{Reason: "terminal", Decisions: 3, Coverage: map[string]int{"z": 1, "a": 2}, Rows: rows}},
		[]byte("one\n\x00two\n")
}

func legacyGzip(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	if _, err := z.Write(raw); err != nil || z.Close() != nil {
		t.Fatal("legacy gzip")
	}
	return buf.Bytes()
}

func TestAuditStreamIdentity(t *testing.T) {
	fixture, segment := auditFixture()
	for _, p := range []audit{{}, {Privacy: &evidence.Unit{}}, fixture} {
		raw, err := journal.Pack(p, segment)
		must(t, err)
		compressed, err := p.pack(segment)
		must(t, err)
		z, err := gzip.NewReader(bytes.NewReader(compressed))
		must(t, err)
		got, err := io.ReadAll(z)
		must(t, err)
		must(t, z.Close())
		if !bytes.Equal(got, raw) {
			t.Fatal("changed v1 journal")
		}
		for _, b := range [][]byte{legacyGzip(t, raw), compressed} {
			decoded, tail, digest, err := readAudit(b, auditBounds)
			must(t, err)
			if digest != journal.Sum(raw) || !bytes.Equal(segment, tail) || !reflect.DeepEqual(p, decoded) {
				t.Fatal("changed observation or digest")
			}
		}
	}
}

func TestAuditStreamLimits(t *testing.T) {
	p, segment := auditFixture()
	raw, err := journal.Pack(p, segment)
	must(t, err)
	b, err := p.pack(segment)
	must(t, err)
	largest := 0
	for _, r := range p.Privacy.Rows {
		largest = max(largest, len(bytesOf(r)))
	}
	lim := auditLimits{len(b), len(raw), largest, len(segment), len(p.Privacy.Rows)}
	_, err = p.compress(segment, lim)
	must(t, err)
	_, _, _, err = readAudit(b, lim)
	must(t, err)
	for _, name := range []string{"compact", "expanded", "record", "segment", "rows"} {
		t.Run(name, func(t *testing.T) {
			small := lim
			switch name {
			case "compact":
				small.compact--
			case "expanded":
				small.expanded--
			case "record":
				small.record--
			case "segment":
				small.segment--
			case "rows":
				small.rows--
			}
			_, err := p.compress(segment, small)
			deny(t, err)
			_, _, _, err = readAudit(b, small)
			deny(t, err)
		})
	}
}

func TestAuditStreamCorruption(t *testing.T) {
	p, segment := auditFixture()
	raw, err := journal.Pack(p, segment)
	must(t, err)
	b := legacyGzip(t, raw)
	reject := func(input []byte) {
		t.Helper()
		_, _, _, err := readAudit(input, auditBounds)
		deny(t, err)
	}
	for _, end := range []int{0, 9, len(b) / 2, len(b) - 8, len(b) - 1} {
		reject(b[:end])
	}
	for _, i := range []int{0, len(b) / 2, len(b) - 8, len(b) - 1} {
		bad := bytes.Clone(b)
		bad[i] ^= 1
		reject(bad)
	}
	reject(append(bytes.Clone(b), 0))
	reject(append(bytes.Clone(b), legacyGzip(t, nil)...))
	// Fixed-Huffman length 3, distance 1 before any literal. References
	// exist only in DEFLATE, never in the observation schema.
	forged := append(bytes.Clone(b[:10]), 0x03, 0x02, 0x00)
	reject(append(forged, make([]byte, 8)...))
	bad := bytes.Clone(raw)
	bad[len(bad)-1] ^= 1
	reject(legacyGzip(t, bad))
	// Even an attacker who recomputes both checksums cannot insert keys,
	// duplicate a seed or smuggle in a reference instead of a string.
	for _, replacement := range []string{`"Seed":2,"Seed":2`, `"Seed":2,"Extra":0`, `"Seed": 2`} {
		body := bytes.Replace(raw[65:], []byte(`"Seed":2`), []byte(replacement), 1)
		reject(legacyGzip(t, append([]byte(journal.Sum(body)+"\n"), body...)))
	}
	body := bytes.Replace(raw[65:], []byte(`"Request":"$ref:0"`), []byte(`"Request":{"$ref":0}`), 1)
	reject(legacyGzip(t, append([]byte(journal.Sum(body)+"\n"), body...)))
}
