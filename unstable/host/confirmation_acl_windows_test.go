package host

import (
	"path/filepath"
	"testing"
)

func TestConfirmationWindowsACL(t *testing.T) {
	f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
	s := f.server
	s.SetCopilotWrites(true)
	p, g, d := bindApproval(t, f)
	r, why := s.Submit(t.Context(), p, Approve(p, g, d, f.finish), d.Proposal, f.finish)
	if !r.OK {
		t.Fatal("private staging failed", why)
	}
	slots, err := filepath.Glob(filepath.Join(s.slot("m1").dir, "confirmation-*"))
	if err != nil || len(slots) != 1 {
		t.Fatal("missing slot")
	}
	root := slots[0]
	dir := filepath.Join(root, "table")
	packet := filepath.Join(dir, "snapshot")
	if !confirmationPrivate(root, true) || !confirmationPrivate(dir, true) || !confirmationPrivate(packet, false) {
		t.Fatal("confirmation ACL grants more than the owner")
	}
	if _, _, code := s.ReconcileConfirmation(p, f.finish.CommandID); code != "DONE" || !confirmationPrivate(packet, false) {
		t.Fatal("replacement lost private ACL")
	}
	f.durable(t, 1)
}
