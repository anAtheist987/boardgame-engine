package host

import (
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/table"
	"testing"
)

// Fault at the host/provider seam, after the kernel checked the preview.
type settledDrift struct{ exec.Engine }

func (e settledDrift) Prepare(q wire.Request, check func(wire.PreviewData) string) exec.Outcome {
	out := e.Engine.Prepare(q, check)
	if q.Cmd == "commit" && check != nil && out.Result.OK {
		d := out.Result.Data.(wire.WriteData)
		d.Events[0].Event.Fields["cost"] = int64(3)
		out.Step.Batches[q.Seat][0].Fields["cost"] = int64(3)
	}
	return out
}

func TestVisibleSettlement(t *testing.T) {
	f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
	s := f.server
	s.SetCopilotWrites(true)
	p, g, d := bindApproval(t, f)
	m := s.slot("m1")
	orig := m.engine
	m.engine = settledDrift{orig}
	r, why := s.Submit(t.Context(), p, Approve(p, g, d, f.finish), d.Proposal, f.finish)
	if r.OK || why != "SETTLEMENT_MISMATCH" || s.SettlementDefects() != 1 {
		t.Fatal("unannounced visible debit admitted", why)
	}
	phaseDenied(t, r, "CONFIRM_REQUIRED")
	if _, found, err := m.log.Lookup(f.finish); found || err != nil {
		t.Fatal("reserved an ID")
	}
	if _, _, code := s.ReconcileConfirmation(p, ""); code != "NO_PENDING" {
		t.Fatal("retained a rejected offer")
	}
	m.engine = orig
	f.durable(t, 0)
}

func TestTrackOvercharge(t *testing.T) {
	field := wire.VisibleEvent{Kind: "pay", Fields: wire.Fields{"balance": int64(4)}}
	hash, _ := wire.Digest(wire.PreviewData{Events: []wire.VisibleEvent{field}})
	a := attempt{seal: &seal{Readback: Readback{Preview: hash, Cost: table.Cost{Known: true, Unit: "chip", Amount: 1}, Source: table.CostSource{Unit: "chip", Event: "pay", Field: "balance", Track: "chips"}}}, view: wire.View{Tracks: []wire.Track{{ID: "chips", Value: 5}}}}
	d := wire.WriteData{Events: []wire.StreamEvent{{Event: field}}, View: wire.View{Tracks: []wire.Track{{ID: "chips", Value: 2}}}}
	out := exec.Outcome{Result: wire.Response{Data: d}, Step: &exec.Step{Batches: map[string][]wire.VisibleEvent{"A": {field}}}}
	if a.settled(nil, wire.Request{Seat: "A"}, out) {
		t.Fatal("track overcharge admitted")
	}
	d.View.Tracks[0].Value = 4
	if !a.settled(nil, wire.Request{Seat: "A"}, out) {
		t.Fatal("exact payment refused")
	}
}
