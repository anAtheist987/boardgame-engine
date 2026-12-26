package storage

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

// Keep the complete canonical round trip as the reference for malformed
// input and for the tagged timing comparison.
func referenceCheckpoint(b []byte) *restorePoint {
	var c checkpoint
	if json.Unmarshal(b, &c) != nil || c.Offset <= 0 {
		return nil
	}
	canonical, err := wire.Canonical(c)
	if err != nil || !bytes.Equal(canonical, b) {
		return nil
	}
	sum := c.Checksum
	c.Checksum = ""
	expected, err := wire.Digest(c)
	if err != nil || sum != expected {
		return nil
	}
	payload, err := base64.StdEncoding.Strict().DecodeString(c.Payload)
	if err != nil || len(payload) == 0 || base64.StdEncoding.EncodeToString(payload) != c.Payload {
		return nil
	}
	return &restorePoint{checkpoint: c, payload: payload}
}

func TestCheckpointCanonicalBytes(t *testing.T) {
	create, _, _, _ := fixture(t)
	c := checkpoint{Pins: create.Genesis.Pins, Offset: 12345, Prefix: digest(nil)}
	c.Pins.GameBuild = "a\n,\"payload\":\"xyz/😀"
	encode := func(payload string) []byte {
		t.Helper()
		x := c
		x.Payload = payload
		var err error
		x.Checksum, err = wire.Digest(x)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := wire.Canonical(x)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	check := func(raw []byte, valid bool) {
		t.Helper()
		ref := referenceCheckpoint(raw)
		copyOfInput := bytes.Clone(raw)
		got := decodeCheckpoint(copyOfInput)
		if !bytes.Equal(raw, copyOfInput) || (ref != nil) != valid || (got != nil) != valid {
			t.Fatal("canonical byte check disagreed with reference", len(raw))
		}
		if got != nil && (!bytes.Equal(ref.payload, got.payload) || ref.IndexDigest != got.IndexDigest || ref.Pins != got.Pins || ref.Offset != got.Offset || ref.Prefix != got.Prefix) {
			t.Fatal("changed checkpoint data")
		}
	}
	for _, idx := range []string{"", digest([]byte("index"))} {
		c.IndexDigest = idx
		for _, p := range [][]byte{{0}, {1, 2}, {3, 4, 5}, {0xff, 0xff, 0xfe, 0xfb}, bytes.Repeat([]byte{0xff}, 65537)} {
			want := encode(base64.StdEncoding.EncodeToString(p))
			got, err := encodeCheckpoint(c, p)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatal("different canonical encoding")
			}
			check(got, true)
		}
		// Each spelling has its own correct checksum. Include nonzero
		// trailing pad bits, optional line breaks and JSON escapes.
		for _, p := range []string{"", "Zg", "Zh==", "Zg=", "Zm9=", "Zg===", "Zg==\n", "Z\rg==", "Zg==Zg==", "Zg== ", "Zg==\"", "\\", "-___"} {
			check(encode(p), false)
		}
		valid := encode("Zg==")
		for _, bad := range [][]byte{
			bytes.Replace(valid, []byte("Zg=="), []byte("Yg=="), 1),
			bytes.Replace(valid, []byte("Zg=="), []byte("\\u005ag=="), 1),
			bytes.Replace(valid, []byte("\"payload\""), []byte("\"paylo\\u0061d\""), 1),
			bytes.Replace(valid, []byte("\"payload\":"), []byte("\"payload\":\"x\",\"payload\":"), 1),
			bytes.Replace(valid, []byte("\"offset\":"), []byte("\"offset\": "), 1),
			append(bytes.Clone(valid), '\n'),
		} {
			check(bad, false)
		}
	}
	// Exercise the large-payload path against the same reference, with
	// independent failures of strict decoding and envelope checksum.
	prefix := strings.Repeat("YWJj", 1<<18)
	valid := encode(prefix + "Zg==")
	check(valid, true)
	check(encode(prefix+"Zh=="), false)
	check(encode(prefix+"Zg==Zg=="), false)
	check(bytes.Replace(valid, []byte("YWJj"), []byte("YWJi"), 1), false)
}
