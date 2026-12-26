package host

import (
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

// SettlementDefects reports only the number of rejected visible settlements.
// No match, seat, command, contents or private game state are collected.
func (s *Server) SettlementDefects() uint64 { return s.settlementDefects.Load() }

// A refusal after a stop would reveal the outcome, even without a reason.
// Never inspect a stopped continuation here. For an uninterrupted move,
// compare both representations of the actor's batch before durable append.
// No other seat, private facts or random stream are inputs.
func (a *attempt) settled(m *match, r wire.Request, out exec.Outcome) bool {
	if a.stopped {
		return true
	}
	d, ok := out.Result.Data.(wire.WriteData)
	if !ok {
		return false
	}
	events := make([]wire.VisibleEvent, len(d.Events))
	for i, row := range d.Events {
		events[i] = row.Event
	}
	h, err := wire.Digest(events)
	if err != nil {
		return false
	}
	batch, err := wire.Digest(out.Step.Batches[r.Seat])
	if err != nil || h != batch {
		return false
	}
	// An empty semantic batch produces one transport notice (projection.batch).
	if len(events) == 1 {
		e := events[0]
		if (e.Kind == "changed" || e.Kind == "ack") && e.Source == "engine" && len(e.Fields) == 0 && len(e.RuleRef) == 1 && e.RuleRef[0] == "BGE:wire#control" {
			events = nil
		}
	}
	p := wire.PreviewData{Events: events, Irreversible: a.irreversible}
	digest, err := wire.Digest(p)
	if err != nil || digest != a.Preview {
		return false
	}
	if a.Terms != nil {
		price, unknown, _ := a.Terms.Quote(m.engine.Pins(), r.Seat, a.view, a.menu, *r.Action, p)
		return price == a.Price && unknown == a.Unknown
	}
	if a.Reader != nil {
		return a.Reader.Quote(r.Seat, a.view, *r.Action, p) == a.Price
	}
	if a.Source.Project(a.view, p) != a.Cost {
		return false
	}
	if a.Source.Track != "" {
		// A visible balance can independently refute a declared upper bound.
		// Gains never offset the event-by-event debit check above.
		for _, old := range a.view.Tracks {
			if old.ID != a.Source.Track {
				continue
			}
			for _, now := range d.View.Tracks {
				if now.ID == old.ID {
					return old.Value-now.Value <= a.Cost.Amount
				}
			}
			return false
		}
	}
	return true
}
