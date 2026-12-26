package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/wire"
)

func TestGateUsage(t *testing.T) {
	base := t.TempDir()
	for _, key := range []string{"TEMP", "TMP", "TMPDIR"} {
		t.Setenv(key, base)
	}
	a := gate.Adapter{
		Game: plugin.Game{ID: "SYN", Load: func(string) (game.Factory, error) {
			t.Fatal("rejected command loaded a game")
			return game.Factory{}, nil
		}},
		Setups: []wire.Config{{Seats: []string{"A"}}},
	}
	c := command{titles: map[string]gate.Adapter{"SYN": a}}
	reject := func(kind string, args ...string) string {
		t.Helper()
		var out, diag strings.Builder
		argv := append([]string{kind, "--out", filepath.Join(base, "store")}, args...)
		if code := c.run(argv, &out, &diag); code != 2 || out.Len() != 0 {
			t.Fatalf("%s exit %d, output %q", kind, code, out.String())
		}
		if entries, err := os.ReadDir(base); err != nil || len(entries) != 0 {
			t.Fatalf("unexpected store contents %v, error %v", entries, err)
		}
		return diag.String()
	}

	bounds := fmt.Sprintf("use --seeds N with 1 to %d ", gate.MaxSeeds)
	for _, tc := range []struct {
		kind string
		args []string
		want string
	}{
		{"fast", []string{"--game", "SYN", "--seeds", "0"}, bounds + "total games per gate across setups"},
		{"privacy", []string{"--game", "SYN", "--seeds=-1"}, bounds + "seeds per setup"},
		{"invariants", []string{"--game", "SYN", "--seeds", strconv.Itoa(gate.MaxSeeds + 1)}, bounds + "seeds per setup"},
		{"conformance", nil, "missing game. Use --game ID with a registered title"},
		{"fast", []string{"--game="}, "missing game. Use --game ID with a registered title"},
		{"fast", []string{"--game", "SYN", "private\nplan fake"}, "unexpected trailing arguments. Remove them and use flags such as --game ID"},
	} {
		want := tc.want + ". See bge gate " + tc.kind + " --help\n"
		if got := reject(tc.kind, tc.args...); got != want {
			t.Errorf("%s diagnostic %q, want %q", tc.kind, got, want)
		}
	}
	for _, n := range []string{"1", strconv.Itoa(gate.MaxSeeds)} {
		if got := reject("fast", "--game", "unknown", "--seeds", n); got != "unregistered title or variant\n" {
			t.Errorf("boundary %s diagnostic %q", n, got)
		}
	}
	for kind, unit := range map[string]string{"fast": "total games per gate", "privacy": "seeds per configuration"} {
		help := reject(kind, "--help")
		if !strings.HasPrefix(help, "Usage of "+kind+":\n") || !strings.Contains(help, unit) || strings.Count(help, "Usage of") != 1 {
			t.Fatalf("unexpected help %q", help)
		}
		for arg, flagName := range map[string]string{"--seeds=bad": "-seeds", "--unknown": "-unknown", "--game": "-game"} {
			got := reject(kind, arg)
			first, rest, ok := strings.Cut(got, "\n")
			if !ok || !strings.Contains(first, flagName) || rest != help {
				t.Errorf("expected one parser error followed by help, got %q", got)
			}
		}
	}
	c.fixtures = &fixtures{flags: flags, allowed: allowed}
	if got := reject("privacy"); got != "missing game. Use --game ID with a registered title. See bgegate privacy --help\n" {
		t.Errorf("fixture diagnostic %q", got)
	}
}
