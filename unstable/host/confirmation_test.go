package host

import (
	"bytes"
	"testing"
	"time"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/table"
)

// Inject changes only at the actual checked-preview callback. The client
// has already made both reads. The real lock, journal, engine and publication
// path stay in use. A missing callback simulates a regressed Prepare.
type changedPreparation struct {
	exec.Engine
	mode    string
	advance func()
	visited bool
}

func (e *changedPreparation) Prepare(r wire.Request, check func(wire.PreviewData) string) exec.Outcome {
	if r.Cmd == "preview" && (e.mode == "cost" || e.mode == "order") {
		out := e.Engine.Prepare(r, nil)
		pv := out.Result.Data.(wire.PreviewData)
		if e.mode == "cost" {
			pv.Events[0].Fields["price"] = int64(1)
		} else {
			pv.Events = append([]wire.VisibleEvent{{Kind: "first", Source: "engine", Fields: wire.Fields{}, RuleRef: phaseEnded().RuleRef}}, pv.Events...)
		}
		out.Result.Data = pv
		return out
	}
	if r.Cmd != "commit" || check == nil {
		return e.Engine.Prepare(r, check)
	}
	e.visited = true
	if e.mode == "skip" {
		return e.Engine.Prepare(r, nil)
	}
	out := e.Engine.Prepare(r, func(p wire.PreviewData) string {
		switch e.mode {
		case "cost":
			p.Events[0].Fields["price"] = int64(2)
		case "event":
			p.Events[0].Kind = "changed"
		case "order":
			p.Events = []wire.VisibleEvent{p.Events[0], {Kind: "first", Source: "engine", Fields: wire.Fields{}, RuleRef: p.Events[0].RuleRef}}
		case "stop":
			p.Stop = &wire.Stop{Reason: "hidden", RuleRef: p.Events[0].RuleRef}
		case "irreversible":
			p.Irreversible = true
		}
		return check(p)
	})
	if e.advance != nil && out.Durable {
		e.advance()
	}
	return out
}

func bindApproval(t *testing.T, f *phaseFixture) (*table.Grant, *table.Grant, Readback) {
	t.Helper()
	s := f.server
	p := principal(t, s)
	g, code := s.Advise(p, time.Minute)
	if code != "" {
		t.Fatal(code)
	}
	key := phaseTable("activity", "principal_key_0001")
	key.Input = "key"
	phaseOK(t, s.Handler(p), key)
	v := phaseOK(t, s.Handler(g), wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"})
	q := f.finish
	q.Cmd, q.CommandID = "preview", ""
	pv := phaseOK(t, s.Handler(g), q).Data.(wire.PreviewData)
	status := phaseOK(t, s.Handler(p), phaseTable("status", "")).Data.(wire.StatusData)
	digest, _ := wire.Digest(status.Policy)
	preview, _ := wire.Digest(pv)
	return p, g, Readback{Proposal: "latest", Key: key.CommandID, Policy: digest, Preview: preview,
		Rev: v.Rev, Expires: time.Now().Add(time.Minute), Source: table.CostSource{Free: true}, Cost: table.Cost{Known: true}}
}

func TestGuardRejectsDrift(t *testing.T) {
	for _, mode := range []string{"cost", "event", "order", "stop", "irreversible", "expiry", "skip", "policy", "key", "missing", "action", "id", "owner", "proposal", "rev", "disabled", "digest", "orders", "unknown-order"} {
		t.Run(mode, func(t *testing.T) {
			pol := phasePolicy()
			opts := phaseOptions{}
			if mode == "orders" || mode == "unknown-order" {
				field := "kind"
				if mode == "unknown-order" {
					field = "missing"
				}
				opts.catalog = table.Catalog{{Kind: "finish", Source: "slot", Field: field}: "string"}
				pol.Orders = []wire.Order{{Kind: "finish", Source: "slot", Field: field, Op: "eq", Value: "other"}}
			}
			f := newPhaseFixture(t, pol, opts)
			s := f.server
			s.SetCopilotWrites(mode != "disabled")
			m := s.slot("m1")
			probe := &changedPreparation{Engine: m.engine, mode: mode}
			m.engine = probe
			p, g, d := bindApproval(t, f)
			q := f.finish
			switch mode {
			case "cost":
				d.Source = table.CostSource{Unit: "CP", Event: "ended", Field: "price"}
				d.Cost = table.Cost{Known: true, Unit: "CP", Amount: 1}
			case "rev":
				d.Rev++
			case "digest":
				d.Policy = "different"
			}
			a := Approve(p, g, d, q)
			if a == nil {
				t.Fatal("invalid positive control")
			}
			expiredAfterPrepare := false
			if mode == "expiry" {
				// Keep the full 250 ms budget through the checked preview.
				// A slow pending-packet sync must not turn this into a test
				// of early expiry. Only the final authority check sees expiry.
				now := d.Expires.Add(-250 * time.Millisecond)
				a.seal.now = func() time.Time { return now }
				probe.advance = func() {
					now = d.Expires
					expiredAfterPrepare = true
				}
			}
			submitter, id := p, d.Proposal
			switch mode {
			case "policy":
				cfg := phaseTable("configure", "replace_policy_001")
				cfg.Policy = &pol
				phaseOK(t, f.owner, cfg)
			case "key":
				input := phaseTable("activity", "next_speech_0001")
				input.Input = "speech"
				phaseOK(t, f.owner, input)
			case "owner":
				submitter = principal(t, s)
			case "proposal":
				id = "previous"
			case "missing":
				a = nil
			case "action":
				q.Action = &wire.Action{Kind: "other", Path: wire.Path{{Name: "kind", IDs: []string{"other"}}}}
			case "id":
				q.CommandID = "substitution_0001"
			}
			out, reason := s.Submit(t.Context(), submitter, a, id, q)
			if out.OK || out.Replayed || out.Receipt != nil || out.Reject == nil {
				t.Fatal("guard accepted changed input")
			}
			switch mode {
			case "cost", "event", "order", "stop", "irreversible", "expiry", "skip", "orders", "unknown-order":
				if !probe.visited {
					t.Fatal("missed preparation")
				}
			}
			if mode == "expiry" && !expiredAfterPrepare {
				t.Fatal("expiry did not reach the final authority check")
			}
			want := map[string]string{"cost": "COST_CHANGED", "event": "PREVIEW_CHANGED", "order": "PREVIEW_CHANGED", "stop": "PREVIEW_CHANGED", "irreversible": "PREVIEW_CHANGED", "expiry": "EXPIRED", "skip": "UNCHECKED", "disabled": "READ_ONLY", "missing": "NO_APPROVAL", "rev": "POSITION_CHANGED", "action": "ACTION_CHANGED", "id": "ACTION_CHANGED", "proposal": "ACTION_CHANGED", "owner": "ACTION_CHANGED"}[mode]
			if want != "" && want != reason {
				t.Fatalf("wrong guard reason %q, expected %q", reason, want)
			}
			for _, r := range []wire.Request{q, f.finish} {
				if _, found, err := m.log.Lookup(r); found || err != nil {
					t.Fatal("guard reserved an ID")
				}
			}
			m.engine = probe.Engine
			s.SetCopilotWrites(true)
			if again, _ := s.Submit(t.Context(), p, a, d.Proposal, f.finish); again.OK || again.Receipt != nil {
				t.Fatal("spent approval revived")
			}
			if mode == "event" {
				duplicate := Approve(p, g, d, f.finish)
				if again, _ := s.Submit(t.Context(), p, duplicate, d.Proposal, f.finish); again.OK {
					t.Fatal("one key authorized two attempts")
				}
			}
			f.durable(t, 0)
		})
	}
}

func TestGuardReceiptParity(t *testing.T) {
	ordinary := newPhaseFixture(t, phasePolicy(), phaseOptions{})
	expect := phaseOK(t, ordinary.owner, ordinary.finish)
	f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
	s := f.server
	p, g, d := bindApproval(t, f)
	s.SetCopilotWrites(true)
	a := Approve(p, g, d, f.finish)
	first, reason := s.Submit(t.Context(), p, a, d.Proposal, f.finish)
	if reason != "" {
		t.Fatal(reason)
	}
	phaseWritten(t, f.finish, first)
	// Simulate a lost reply and a retired adviser. Reconciliation requires
	// the same authorized principal, but never another write permission.
	s.Revoke(g)
	s.SetCopilotWrites(false)
	retry, _ := s.Submit(t.Context(), p, a, d.Proposal, f.finish)
	if !retry.Replayed {
		t.Fatal("lost reply was not recovered")
	}
	retry.Replayed = false
	view := wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"}
	for _, pair := range [][2]wire.Response{{expect, first}, {first, retry},
		{phaseOK(t, ordinary.owner, view), phaseOK(t, f.owner, view)}} {
		l, _ := wire.Canonical(pair[0])
		r, _ := wire.Canonical(pair[1])
		if !bytes.Equal(l, r) {
			t.Fatal("receipt or view bytes changed")
		}
	}
	s.Revoke(p)
	denied, _ := s.Submit(t.Context(), p, a, d.Proposal, f.finish)
	phaseDenied(t, denied, "NOT_YOURS")
	f.durable(t, 1)
}

func TestGuardTitlePrice(t *testing.T) {
	for _, mode := range []string{"changed", "unknown", "other-title", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
			s := f.server
			s.SetCopilotWrites(true)
			p, g, d := bindApproval(t, f)
			d.Source, d.Cost = table.CostSource{}, table.Cost{}
			d.Game, d.Price = g.AdviceGame(), "2 credits, 1 token"
			d.Reader = func(string, wire.View, wire.Action, wire.PreviewData) map[string]int64 {
				if mode == "unknown" {
					return nil
				}
				return map[string]int64{"credits": 2, "token": 1}
			}
			switch mode {
			case "changed":
				d.Price = "2 credits"
			case "other-title":
				d.Game = "other"
			}
			a := Approve(p, g, d, f.finish)
			if a == nil {
				t.Fatal("missing guard")
			}
			out, why := s.Submit(t.Context(), p, a, d.Proposal, f.finish)
			if mode == "mixed" {
				phaseWritten(t, f.finish, out)
				f.durable(t, 1)
			} else {
				if out.OK || why != "COST_CHANGED" || out.Receipt != nil {
					t.Fatal("incorrect price admitted", why)
				}
				f.durable(t, 0)
			}
		})
	}
}
