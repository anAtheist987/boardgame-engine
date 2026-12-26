package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/wire"
)

func TestFastCaptureFailure(t *testing.T) {
	// Invalid UTF-8 fails canonicalization before evidence.Start or any
	// provider call. Guard that precondition even if wire rules change.
	cfg := wire.Config{Scenario: "private-input\xff", Seats: []string{"A"}}
	if _, err := wire.Canonical(cfg); err == nil {
		t.Fatal("expected invalid configuration")
	}
	for _, n := range []int{1, 2} {
		base := t.TempDir()
		a := gate.Adapter{Game: plugin.Game{ID: "SYN"}, Setups: []wire.Config{cfg, cfg}[:n]}
		c := command{titles: map[string]gate.Adapter{"SYN": a}}
		args := []string{"fast", "--game", "SYN", "--seeds", strconv.Itoa(n)}
		var root string
		if n == 1 {
			for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
				t.Setenv(key, base)
			}
		} else {
			name := "two setups"
			if runtime.GOOS != "windows" {
				name += "\nplan bogus\r\nprivacy evidence fake\x1b"
			}
			root = filepath.Join(base, name)
			args = append(args, "--out", root)
		}
		var out strings.Builder
		if code := c.run(args, &out, &out); code != 2 {
			t.Fatalf("capture exit %d", code)
		}
		if n == 1 {
			entries, err := os.ReadDir(base)
			if err != nil || len(entries) != 1 || !entries[0].IsDir() {
				t.Fatal("missing default output root")
			}
			root = filepath.Join(base, entries[0].Name())
		}
		var want strings.Builder
		want.WriteString("state-imports not-checked (no --source)\n")
		for i := range n {
			dir := root
			if n > 1 {
				dir = filepath.Join(root, fmt.Sprintf("setup-%d", i))
			}
			for _, kind := range []string{"conformance", "invariants", "privacy"} {
				path := filepath.Join(dir, kind)
				field := "path " + path
				if n == 2 && runtime.GOOS != "windows" {
					field = "escaped path " + strconv.Quote(path)
				}
				fmt.Fprintf(&want, "%s capture failed\nattempted setup-%d %s\n", kind, i, field)
			}
		}
		if out.String() != want.String() {
			t.Fatalf("unexpected fast diagnostics for %d setups", n)
		}
	}
}

func TestFastEvidenceLines(t *testing.T) {
	for i, tc := range []struct {
		path  string
		quote bool
	}{
		{"relative path/例/privacy", false},
		{"dir\\privacy", false},
		{`two setups\例 O'Brien\$HOME $cash\privacy`, false},
		{`escaped path\privacy`, false},
		{`escaped evidence\privacy capture failed\privacy`, false},
		{"a\nprivacy capture failed\nattempted setup-1 path fake", true},
		{"a\nplan bogus\r\nprivacy evidence fake", true},
		{"tab\tcontrol\x1b", true},
		{"separator\u2028", true},
		{"paragraph\u2029plan bogus", true},
		{"next\u0085privacy evidence fake", true},
		{"bad\xff", true},
	} {
		label, display := "", tc.path
		if tc.quote {
			label, display = "escaped ", strconv.Quote(tc.path)
		}
		var out strings.Builder
		reportFastFailure(&out, "privacy", 1, tc.path)
		if out.String() != "privacy capture failed\nattempted setup-1 "+label+"path "+display+"\n" {
			t.Fatalf("unexpected failure lines in case %d", i)
		}
		out.Reset()
		reportFastEvidence(&out, "privacy", tc.path, "digest")
		if out.String() != "privacy "+label+"evidence "+display+"\nplan digest\n" {
			t.Fatalf("unexpected evidence or plan line in case %d", i)
		}
	}
}
