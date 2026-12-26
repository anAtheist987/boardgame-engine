package storage

import (
	"strings"
	"testing"
)

// The prefix index, checkpoint and authoritative state hash share this
// spelling. Compare every single-byte substitution to the format grammar.
func TestCanonicalDigestAlphabet(t *testing.T) {
	const scheme = "sha256:"
	s := scheme + strings.Repeat("0123456789abcdef", 4)
	for _, bad := range []string{"", s[1:], s[:len(s)-1], s + "0", " " + s} {
		if validDigest(bad) {
			t.Fatal("accepted a digest of the wrong width")
		}
	}
	buf := []byte(s)
	for i := range buf {
		for c := range 256 {
			buf[i] = byte(c)
			want := strings.ContainsRune("0123456789abcdef", rune(c))
			if i < len(scheme) {
				want = buf[i] == s[i]
			}
			if validDigest(string(buf)) != want {
				t.Fatalf("unexpected acceptance at byte %d with value %d", i, c)
			}
		}
		buf[i] = s[i]
	}
}
