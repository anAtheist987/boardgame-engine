package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"testing"

	"bge.invalid/engine/gate/conformance"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/wire"
)

var wantParity = flag.String("parity", "", "independently recorded ordinary transcript SHA-256")

// Hash the complete ordinary tapes, including requests, replies, private
// durable steps, all-seat replay and checkpoint observations. Never export
// the material itself. Exercise the comparator with planted durable drift.
func parity(t *testing.T, drift bool) string {
	t.Helper()
	h := sha256.New()
	enc := json.NewEncoder(h)
	for _, game := range []string{"DEMO", "TESTGAME"} {
		a, _ := lookup(game)
		for seed := range uint64(2) {
			u, events := conformance.Capture(a, 0, seed)
			if u.Reason != "terminal" || enc.Encode(u) != nil {
				t.Fatal("capture")
			}
			for _, e := range events {
				if e.Step == nil {
					continue
				}
				step := *e.Step
				if drift && step.Seq == 2 {
					step.UndoFloor++
				}
				b, err := wire.Canonical(struct{ Step exec.Step }{step})
				if err != nil || enc.Encode(b) != nil {
					t.Fatal("step")
				}
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
func TestParity(t *testing.T) {
	got := parity(t, false)
	if got == parity(t, true) {
		t.Fatal("missed durable drift")
	}
	if *wantParity != "" && got != *wantParity {
		t.Fatal("ordinary parity mismatch")
	}
	t.Log("ordinary", got)
}
