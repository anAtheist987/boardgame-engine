//go:build bge_test

package exec_test

import (
	"testing"

	"bge.invalid/engine/kernel/exec"
)

func TestTaggedFrontierHash(t *testing.T) {
	h := create(t, "serial", "A")
	if digest, err := exec.TestStateHash(h.fresh()); err == nil || digest != "" {
		t.Fatal("empty engine has no confirmed frontier")
	}
	before, err := exec.TestStateHash(h.e)
	if err != nil || before != h.journal[0].o.Step.StateHash {
		t.Fatal("creation hash mismatch")
	}
	action := move("A", "p1@1", "increment", 1)
	if !h.send(preview(action)).OK {
		t.Fatal("preview failed")
	}
	if digest, err := exec.TestStateHash(h.e); err != nil || digest != before {
		t.Fatal("preview changed the frontier")
	}
	if !h.send(action).OK {
		t.Fatal("commit failed")
	}
	after, err := exec.TestStateHash(h.e)
	if err != nil || after == before || after != h.journal[1].o.Step.StateHash {
		t.Fatal("commit hash mismatch")
	}
}
