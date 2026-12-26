//go:build bge_test

package proof

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"os/exec"
	"testing"
	"time"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/gametest"
	"bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/wire"
)

var crashDir = flag.String("gt-crash-dir", "", "child store")
var crashPoint = flag.String("gt-crash-point", "", "child crash point")

// Exercise the real exit hook only in a child with its own disposable store.
// Compare the retry to the in-memory simulation after both sides recover.
func TestCrashParity(t *testing.T) {
	cfg := wire.Config{Scenario: "single", Seats: []string{"A"}}
	q := wire.Request{V: 1, Match: "test", Seat: "A", Cmd: "commit", Basis: "p1@1", CommandID: "crash_finish_0001",
		Action: &wire.Action{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}}}
	open := func(t *testing.T, dir string) (*host.Server, *table.Grant) {
		s, err := host.Open(t.Context(), dir, demo.Factory())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if s.Close() != nil {
				t.Error("close")
			}
		})
		g, code := s.Grant(table.Binding{Role: table.Principal, Seat: "A", Match: "test", Create: true}, time.Minute)
		if code != "" {
			t.Fatal(code)
		}
		return s, g
	}
	if *crashDir != "" {
		s, g := open(t, *crashDir)
		s.TestSetup(&[32]byte{}, "")
		h := s.Handler(g)
		if r := h(t.Context(), wire.Request{V: 1, Match: "test", Seat: "A", Cmd: "new", CommandID: "gametest_create_01", Game: "DEMO", Config: &cfg}); !r.OK {
			t.Fatal(r.Reject)
		}
		if err := s.TestCrashAt("test", *crashPoint); err != nil {
			t.Fatal(err)
		}
		h(t.Context(), q)
		t.Fatal("real hook failed to exit")
	}
	for _, point := range []string{"append", "synced", "checkpoint", "cache-write", "cache-replace"} {
		t.Run(point, func(t *testing.T) {
			dir := t.TempDir()
			c := exec.Command(os.Args[0], "-test.run=^TestCrashParity$", "-gt-crash-dir="+dir, "-gt-crash-point="+point)
			hide(c)
			data, err := c.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 86 {
				t.Fatalf("missing crash: %v %s", err, data)
			}
			s, g := open(t, dir)
			want := s.Handler(g)(t.Context(), q)
			m := gametest.New(t, demo.Factory(), cfg)
			if err := gametest.TestCrashAt(m, point); err != nil {
				t.Fatal(err)
			}
			if r := m.Do(q); r.OK || r.Reject.Code != "OUTCOME_UNKNOWN" {
				t.Fatal("missing interruption")
			}
			got := m.Restart().Do(q)
			if !want.OK || !bytes.Equal(gametest.Canonical(t, want), gametest.Canonical(t, got)) {
				t.Fatal("recovered reply differs")
			}
		})
	}
}
