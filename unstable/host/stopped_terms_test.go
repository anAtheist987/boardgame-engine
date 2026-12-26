package host

import (
	"testing"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/table"
)

// A changed boundary, even one with the same price and explanation, must
// be caught by the digest of the checked prefix. Orders must still resolve.
type stoppedEngine struct {
	exec.Engine
	mode    string
	checked bool
}

func (e *stoppedEngine) Prepare(q wire.Request, check func(wire.PreviewData) string) exec.Outcome {
	stop := func(p wire.PreviewData) wire.PreviewData {
		p.Stop = &wire.Stop{Reason: "random", RuleRef: p.Events[0].RuleRef}
		p.Irreversible = true
		return p
	}
	if q.Cmd == "preview" {
		out := e.Engine.Prepare(q, nil)
		out.Result.Data = stop(out.Result.Data.(wire.PreviewData))
		return out
	}
	if q.Cmd == "commit" && check != nil {
		return e.Engine.Prepare(q, func(p wire.PreviewData) string {
			e.checked = true
			p = stop(p)
			if e.mode == "stop" {
				p.Stop.Reason = "hidden"
			}
			return check(p)
		})
	}
	return e.Engine.Prepare(q, check)
}

func TestStoppedApproval(t *testing.T) {
	for _, mode := range []string{"stop", "wording", "card", "unknown-order"} {
		t.Run(mode, func(t *testing.T) {
			pol := phasePolicy()
			opts := phaseOptions{}
			if mode == "unknown-order" {
				opts.catalog = table.Catalog{{Kind: "finish", Source: "ended", Field: "amount"}: "int"}
				pol.Orders = []wire.Order{{Kind: "finish", Source: "ended", Field: "amount", Op: "le", Value: int64(1)}}
			}
			f := newPhaseFixture(t, pol, opts)
			s := f.server
			s.SetCopilotWrites(true)
			m := s.slot("m1")
			probe := &stoppedEngine{Engine: m.engine, mode: mode}
			m.engine = probe
			owner, g, d := bindApproval(t, f)
			d.Source, d.Cost = table.CostSource{}, table.Cost{}
			d.Game, d.Price, d.Unknown = g.AdviceGame(), "no resource payment, discard dagger", "which card you draw"
			d.Terms = func(kernel.Versions, string, wire.View, wire.ActionNode, wire.Action, wire.PreviewData) (map[string]int64, []string, string, string) {
				return map[string]int64{}, []string{"discard dagger"}, "which card you draw", ""
			}
			if mode == "wording" {
				d.Unknown = "which tile appears"
			}
			if mode == "card" {
				d.Price = "no resource payment, discard diplomacy"
			}
			approval := Approve(owner, g, d, f.finish)
			out, why := s.Submit(t.Context(), owner, approval, d.Proposal, f.finish)
			if !probe.checked || out.OK || out.Receipt != nil || out.Reject == nil || out.Reject.Code != "CONFIRM_REQUIRED" {
				t.Fatal("failed to reject at admission", why)
			}
			want := map[string]string{"stop": "PREVIEW_CHANGED", "wording": "COST_CHANGED", "card": "COST_CHANGED"}[mode]
			if why != want {
				t.Fatal(why, want)
			}
			f.durable(t, 0)
		})
	}
}
