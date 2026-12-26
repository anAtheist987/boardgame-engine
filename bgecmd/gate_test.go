package bgecmd

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/game"
	"bge.invalid/engine/gate/testgame"
	"bge.invalid/engine/plugin"
)

func TestGateRemoteRouting(t *testing.T) {
	dir := t.TempDir()
	// Ordinary remote dispatch must stop at config loading, before Git or SSH.
	t.Setenv("BGE_REMOTE_CONFIG", filepath.Join(dir, "absent.json"))
	cfg := filepath.Join(dir, "peer config.json")
	if err := os.WriteFile(cfg, []byte(`{"runsRoot":"/runs"}`), 0600); err != nil {
		t.Fatal(err)
	}
	// An empty roster stops the real paired controller before provisioning.
	// The invalid default roster catches failure to select the paired roster.
	composed := Options{PairedGames: func() []plugin.Game { return nil }}
	invalid := plugin.Game{}
	for _, tc := range []struct {
		name  string
		flags []string
	}{
		{"split", []string{"--remote", cfg}},
		{"inline", []string{"--remote=" + cfg}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := filepath.Join(dir, tc.name)
			args := append([]string{"gate", "paired"}, tc.flags...)
			args = append(args, "--game", "MISSING", "--out", job)
			var out bytes.Buffer
			rc := composed.Run(t.Context(), args, nil, &out, invalid)
			if rc != 2 || !strings.HasPrefix(out.String(), "Reference only.") {
				t.Fatalf("paired dispatch: exit %d, output %q", rc, out.String())
			}
			// Only the Windows controller opens the config and creates the
			// job before rejecting the missing game. A usage error cannot pass.
			if runtime.GOOS == "windows" {
				if st, err := os.Stat(job); err != nil || !st.IsDir() {
					t.Fatalf("paired did not consume the config and output flags: %v", err)
				}
			}
		})
	}
	t.Run("default-roster", func(t *testing.T) {
		var out bytes.Buffer
		rc := Run(t.Context(), []string{"gate", "paired", "status", "--remote", cfg, "--out", filepath.Join(dir, "missing")}, nil, &out)
		if rc != 2 || !strings.HasPrefix(out.String(), "Reference only.") {
			t.Fatalf("paired status: exit %d, output %q", rc, out.String())
		}
	})
	t.Run("certify", func(t *testing.T) {
		var out bytes.Buffer
		rc := composed.Run(t.Context(), []string{"gate", "certify", "--game", "MISSING", "--remote", cfg}, nil, &out, invalid)
		if rc != 2 || !strings.Contains(out.String(), "certify blocked. Next step: bge gate certify ") {
			t.Fatalf("certify must reject --remote itself: exit %d, output %q", rc, out.String())
		}
	})
	t.Run("fast", func(t *testing.T) {
		var out bytes.Buffer
		rc := composed.Run(t.Context(), []string{"gate", "fast", "--game", "DEMO", "--remote"}, nil, &out, invalid)
		if rc != 1 || out.Len() != 0 {
			t.Fatalf("expected ordinary remote config failure: exit %d, output %q", rc, out.String())
		}
	})
}

func TestGateCatalog(t *testing.T) {
	invoke := func(want int, args []string, games ...plugin.Game) string {
		t.Helper()
		var b bytes.Buffer
		if code := Run(t.Context(), append([]string{"gate"}, args...), nil, &b, games...); code != want {
			t.Fatalf("exit %d, want %d: %s", code, want, &b)
		}
		return b.String()
	}
	dir := filepath.Join(t.TempDir(), "bundle")
	args := []string{"conformance", "--game", "DEMO", "--out", dir}
	g := demo.Game()
	unconfigured := g
	unconfigured.GateSetups = nil
	mismatch := g
	mismatch.Load = testgame.Plugin().Load
	for _, catalog := range [][]plugin.Game{nil, {unconfigured}, {g, g}, {mismatch}, {testgame.Plugin()}} {
		invoke(2, args, catalog...)
	}
	args[2] = "demo"
	invoke(2, args, g) // no implicit uppercase fallback
	args[2] = "DEMO"
	invoke(2, append(args, "--mutant", "view"), g)
	invoke(0, args, g)
	judge := []string{"judge", dir}
	invoke(2, judge, testgame.Plugin())
	if !strings.Contains(invoke(0, judge, g), `"Status":"pass"`) {
		t.Fatal("missing verdict")
	}
	invoke(2, args, g) // never overwrite
	args[2] = "TESTGAME"
	args[4] = dir + "-other"
	invoke(2, args, g)
	invoke(0, args, testgame.Plugin())
	invoke(0, []string{"judge", args[4]}, testgame.Plugin())
}

func TestGateRepin(t *testing.T) {
	g := demo.Game()
	calls := 0
	g.Load = func(string) (game.Factory, error) {
		f := demo.Factory()
		calls++
		if calls > 1 {
			f.Versions.Data += "-drift"
		}
		return f, nil
	}
	var b bytes.Buffer
	dir := filepath.Join(t.TempDir(), "bundle")
	if Run(t.Context(), []string{"gate", "conformance", "--game", "DEMO", "--out", dir}, nil, &b, g) != 0 {
		t.Fatal("capture did not seal the failure")
	}
	if run(t.Context(), []string{"gate", "judge", dir}, nil, &b) != 1 || !strings.Contains(b.String(), `"Status":"fail"`) {
		t.Fatal("accepted a loader that changed pins", b.String())
	}
}
