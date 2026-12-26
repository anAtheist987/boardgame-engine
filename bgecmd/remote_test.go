package bgecmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/judge"
	"bge.invalid/engine/gate/remote"
)

func TestRemoteGateArgs(t *testing.T) {
	for _, bad := range [][]string{
		{"--remote"}, {"fast", "--remote", "--remote"}, {"fast", "--remote", "--out"}, {"fast", "--remote", "--out=a", "--out", "b"}, {"fast", "--remote", "--out="},
	} {
		if _, _, err := remoteGateArgs(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	want := []string{"fast", "--game", "example", "--seeds=7"}
	got, dest, err := remoteGateArgs([]string{"fast", "--game", "example", "--out", "dest", "--remote", "--seeds=7"})
	if err != nil || dest != "dest" || !reflect.DeepEqual(got, want) {
		t.Error(got, dest, err)
	}
}

// TestRemoteGateCLI sends the clean checkout's HEAD to the configured remote.
// Opt in explicitly, even on a machine normally used to run remote commands.
func TestRemoteGateCLI(t *testing.T) {
	if os.Getenv("BGE_TEST_REMOTE") != "1" {
		t.Skip("set BGE_TEST_REMOTE=1 and BGE_REMOTE_CONFIG to run the live gate")
	}
	t.Chdir("../..")
	cfg, err := remote.LoadConfig(remote.Overrides{}, nil)
	if err != nil || cfg.QueueCommand == "" {
		t.Fatal("live CLI test requires a configured queue")
	}
	var out bytes.Buffer
	if rc := Run(t.Context(), []string{"remote", "sh", "--", "printf", "%s\\n", "--json"}, nil, &out); rc != 0 || !strings.Contains(out.String(), "\n--json\n") || !strings.Contains(out.String(), " queued position ") {
		t.Fatalf("remote sh: exit %d, got %q", rc, out.String())
	}
	out.Reset()
	dest := filepath.Join(t.TempDir(), "gate evidence")
	args := []string{"gate", "fast", "--game", "DEMO", "--remote", "--out", dest}
	if rc := Run(t.Context(), args, nil, &out); rc != 0 {
		t.Fatalf("remote fast: exit %d\n%s", rc, &out)
	}
	t.Log(out.String())
	for _, kind := range []string{"conformance", "invariants", "privacy"} {
		dir := filepath.Join(dest, kind)
		raw, err := os.ReadFile(filepath.Join(dir, "plan.json"))
		var p evidence.Plan
		if err != nil || json.Unmarshal(raw, &p) != nil || p.Gate != kind || p.Pins.Game != "DEMO" || len(p.Seeds) != 200 {
			t.Fatalf("%s: invalid plan: %v", kind, err)
		}
		// Bind the fetched plan to the remote command's output.
		_, line, found := strings.Cut(out.String(), "plan "+evidence.Hash(raw)+"\n")
		line, _, _ = strings.Cut(line, "\n")
		var v judge.Verdict
		want := "pass"
		if kind == "privacy" {
			want = "not-applicable"
		}
		if !found || json.Unmarshal([]byte(line), &v) != nil || v.Status != want || v.Units != 200 || kind == "invariants" && v.Coverage["crash"] != 600 {
			t.Fatalf("%s: wrong verdict %q", kind, line)
		}
		units, err := os.ReadDir(filepath.Join(dir, "units"))
		if err != nil || len(units) != v.Units {
			t.Fatalf("%s: received %d units: %v", kind, len(units), err)
		}
	}
	if rc := Run(t.Context(), args, nil, &out); rc != 2 {
		t.Fatalf("overwrite: exit %d", rc)
	}
}
