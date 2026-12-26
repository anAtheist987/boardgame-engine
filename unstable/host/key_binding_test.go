package host

import (
	"context"
	"testing"
	"time"

	"bge.invalid/engine/kernel/wire"
)

func TestKeyReservation(t *testing.T) {
	f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
	s := f.server
	s.SetCopilotWrites(true)
	p, g, d := bindApproval(t, f)
	sibling, code := s.Advise(p, time.Minute)
	if code != "" {
		t.Fatal(code)
	}
	phaseOK(t, s.Handler(sibling), wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"})
	k := phaseTable("activity", "key_reservation_01")
	k.Input = "key"
	phaseOK(t, s.Handler(p), k)
	d.Key = k.CommandID
	a := Approve(p, g, d, f.finish)
	again := Approve(p, g, d, f.finish)
	if a == nil || again == nil {
		t.Fatal("missing approval")
	}
	changed := f.finish
	changed.CommandID = "other_command_001"
	if Approve(p, g, d, changed) != nil || Approve(p, sibling, d, f.finish) != nil {
		t.Fatal("one activity bound twice")
	}
	other := d
	other.Proposal = "different"
	if Approve(p, g, other, f.finish) != nil {
		t.Fatal("proposal changed after binding")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out, _ := s.Submit(ctx, p, a, d.Proposal, f.finish)
	phaseDenied(t, out, "INTERNAL")
	if r, _ := s.Submit(t.Context(), p, again, d.Proposal, f.finish); r.OK || r.Receipt != nil {
		t.Fatal("cancelled key revived")
	}
	f.durable(t, 0)
}
