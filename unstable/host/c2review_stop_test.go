//go:build bge_test && c2review

package host

import (
	"testing"
	"time"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/table"
)

// A real kernel transaction with an observable one-unit entry fee and a
// second, automatic two-unit debit after the first stop. The counter is
// test instrumentation only. No outcome depends on its value.
type c2Stopped struct {
	sampleProvider
	reason  string
	fixed   bool
	crossed int
}

func (p *c2Stopped) Expand(sampleState, string, string, string, wire.Path, *string) (wire.ActionNode, error) {
	n := int64(1)
	return wire.ActionNode{Slot: wire.Slot{Name: "kind", Kind: "enum", RuleRef: wire.Refs{"TEST:rules#1"}}, Total: &n, Completeness: "exact",
		Options: []wire.Option{{ID: "enter", Label: "Enter", Leaf: true, Path: wire.Path{{Name: "kind", IDs: []string{"enter"}}}}}}, nil
}
func (p *c2Stopped) Apply(tx *exec.Tx[sampleState], _, _ string, a wire.Action) error {
	if a.Kind != "enter" {
		return exec.Reject("ILLEGAL_ACTION", "kind", wire.Refs{"TEST:rules#1"})
	}
	if err := sampleFact(tx, "entry", 1); err != nil {
		return err
	}
	refs := wire.Refs{"TEST:rules#1"}
	if p.reason == "random" {
		if _, err := tx.Draw(2, refs); err != nil {
			return err
		}
	} else if err := tx.Boundary(wire.Stop{Reason: p.reason, RuleRef: refs}); err != nil {
		return err
	}
	p.crossed++
	if p.fixed {
		return sampleFact(tx, "complete", 1)
	}
	return sampleFact(tx, "extra", 3)
}
func (p *c2Stopped) Observe(s sampleState, seat string) (wire.View, error) {
	v, err := p.sampleProvider.Observe(s, seat)
	v.Tracks[1] = wire.Track{ID: "chips", Value: 5 - s.Roll, Max: 5}
	return v, err
}
func (p *c2Stopped) Redact(f exec.Fact, seat string) (*wire.VisibleEvent, error) {
	e, err := p.sampleProvider.Redact(f, seat)
	if f.Kind == "entry" {
		e.Fields["amount"] = int64(1)
	}
	if f.Kind == "extra" {
		e.Fields["amount"] = int64(2)
	}
	return e, err
}
func (p *c2Stopped) Allow(ns, _ string, fields wire.Fields) bool {
	return ns == "event" && len(fields) <= 1
}

func c2StopCase(t *testing.T, reason, route string) {
	t.Helper()
	provider := &c2Stopped{reason: reason, fixed: route == "fixed"}
	s := openServer(t, t.TempDir())
	pins := probeFactory(&probeEngine{}).Versions
	if err := s.Register(exec.Bind[sampleState](provider, pins, "uncertified")); err != nil {
		t.Fatal(err)
	}
	s.TestSetup(&[32]byte{3}, "")
	s.SetCopilotWrites(true)
	owner := principal(t, s)
	h := s.Handler(owner)
	create := newRequest()
	create.Config.Seats = []string{"A", "B"}
	phaseOK(t, h, create)
	cfg := phaseTable("configure", "configure_stop_001")
	pol := phasePolicy()
	cfg.Policy = &pol
	phaseOK(t, h, cfg)
	advice, code := s.Advise(owner, time.Minute)
	if code != "" {
		t.Fatal(code)
	}
	key := phaseTable("activity", "stop_review_key_01")
	key.Input = "key"
	phaseOK(t, h, key)
	view := wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"}
	v := phaseOK(t, s.Handler(advice), view)
	data := v.Data.(wire.ViewData)
	q := wire.Request{V: 1, Cmd: "preview", Match: "m1", Seat: "A", Basis: kernel.Basis(data.View.Prompts[0]), Action: &wire.Action{Kind: "enter", Path: wire.Path{{Name: "kind", IDs: []string{"enter"}}}}}
	pv := phaseOK(t, s.Handler(advice), q).Data.(wire.PreviewData)
	if pv.Stop == nil || pv.Stop.Reason != reason || !pv.Irreversible || len(pv.Events) != 1 || pv.Events[0].Kind != "entry" || provider.crossed != 0 {
		t.Fatal("bad preview boundary")
	}
	q.Cmd, q.CommandID = "commit", "review_stopped_001"
	d := Readback{Proposal: "shown", Key: key.CommandID, Rev: v.Rev, Expires: time.Now().Add(time.Minute), Policy: traceDigest(t, pol), Preview: traceDigest(t, pv)}
	calls := 0
	switch route {
	case "scalar":
		d.Source = table.CostSource{Unit: "chip", Event: "entry", Field: "amount"}
		d.Cost = table.Cost{Known: true, Unit: "chip", Amount: 1}
	case "free":
		d.Source = table.CostSource{Free: true}
		d.Cost = table.Cost{Known: true}
	case "reader":
		d.Game, d.Price = pins.Game, "1 chip"
		d.Reader = func(string, wire.View, wire.Action, wire.PreviewData) map[string]int64 {
			return map[string]int64{"chip": 1}
		}
	default:
		d.Game, d.Price, d.Unknown = pins.Game, "1 chip", "the outcome"
		d.Terms = func(got kernel.Versions, seat string, view wire.View, menu wire.ActionNode, a wire.Action, checked wire.PreviewData) (map[string]int64, []string, string, string) {
			calls++
			if !got.Matches(advice.AdvicePins()) || seat != "A" || len(menu.Options) != 1 || menu.Options[0].ID != a.Kind || len(view.Tracks) != 2 || provider.crossed != 0 || traceDigest(t, checked) != d.Preview {
				t.Fatal("quote did not run on checked actor inputs before settlement")
			}
			if route == "refuse" {
				return nil, nil, "", "possible extra debit"
			}
			return map[string]int64{"chip": 1}, nil, d.Unknown, ""
		}
	}
	seal := Approve(owner, advice, d, q)
	if seal == nil {
		t.Fatal("missing approval")
	}
	out, why := s.Submit(t.Context(), owner, seal, d.Proposal, q)
	if route == "refuse" || route == "reader" {
		if out.OK || why != "COST_CHANGED" || provider.crossed != 0 {
			t.Fatal("refused terms settled", why)
		}
		if _, found, err := s.slot("m1").log.Lookup(q); err != nil || found {
			t.Fatal("refusal reserved command")
		}
		return
	}
	if route == "scalar" || route == "free" {
		if !out.OK {
			if out.Reject == nil || out.Reject.Code != "CONFIRM_REQUIRED" || provider.crossed != 0 {
				t.Fatal("wrong stop rejection", why)
			}
			return
		}
	}
	if !out.OK || out.Receipt == nil || provider.crossed != 1 {
		t.Fatal("settlement missing", why, out.Reject)
	}
	if d.Terms != nil && calls != 1 {
		t.Fatal("unexpected terms calls", calls)
	}
	result := out.Data.(wire.WriteData)
	balance := result.View.Tracks[1].Value
	if route == "fixed" {
		if balance != 4 {
			t.Fatal("wrong positive price")
		}
		return
	}
	if balance != 2 || len(result.Events) != 2 || result.Events[1].Event.Kind != "extra" {
		t.Fatal("missing extra charge control")
	}
	retry, _ := s.Submit(t.Context(), owner, seal, d.Proposal, q)
	if !retry.Replayed || !retry.OK || provider.crossed != 1 {
		t.Fatal("settled twice")
	}
	if route == "bad-proof" {
		t.Log("deliberately wrong title proof accepted, no settlement comparison")
		return
	}
	t.Fatal("stopped action paid three chips with no positive title rule")
}

func TestC3GapScalar(t *testing.T) {
	for _, reason := range []string{"random", "hidden", "other-seat"} {
		for _, route := range []string{"scalar", "free"} {
			t.Run(reason+"/"+route, func(t *testing.T) { c2StopCase(t, reason, route) })
		}
	}
}

func TestC3Terms(t *testing.T) {
	for _, reason := range []string{"random", "hidden", "other-seat"} {
		for _, route := range []string{"reader", "refuse", "fixed", "bad-proof"} {
			t.Run(reason+"/"+route, func(t *testing.T) { c2StopCase(t, reason, route) })
		}
	}
}
