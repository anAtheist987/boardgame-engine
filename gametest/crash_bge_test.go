//go:build bge_test

package gametest

import "testing"

func TestCrashRecovery(t *testing.T) {
	for _, point := range []string{"append", "synced", "checkpoint", "cache-write", "cache-replace"} {
		t.Run(point, func(t *testing.T) {
			m := demoMatch(t, CheckpointEvery(1))
			if TestCrashAt(m, "unknown") == nil || TestCrashAt(m, point) != nil {
				t.Fatal("arm")
			}
			q := finish()
			if r := m.Do(q); r.OK || r.Reject.Code != "OUTCOME_UNKNOWN" {
				t.Fatal("missing crash")
			}
			n := m.RestartFromCheckpoint()
			if r := n.Must(n.Do(q)); r.Replayed != (point != "append") {
				t.Fatal("wrong surviving prefix")
			}
			if h, err := TestStateHash(n); err != nil || h != n.Journal().StateHash(1) {
				t.Fatal("hash drift")
			}
			if _, err := TestResample(n, "A", Seed([32]byte{})); err == nil {
				t.Fatal("sampled unsupported title")
			}
		})
	}
}
