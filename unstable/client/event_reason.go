package client

import (
	"slices"
	"strconv"

	"bge.invalid/engine/kernel/wire"
)

// WhyData contains citations, not a description of the event. Look up
// that exact event on the same seat. Its number is not a board revision.
func (o Output) eventReason(b *page, req wire.Request, read func(wire.Request) wire.Response, interactive bool) bool {
	if req.EventID < 1 {
		return false
	}
	after := req.EventID - 1
	log := read(wire.Request{V: wire.Version, Cmd: "log", Match: req.Match, Seat: req.Seat, After: &after, Limit: 1})
	page, ok := log.Data.(wire.LogData)
	if !log.OK || !ok || len(page.Events) != 1 || page.Events[0].EventID != req.EventID {
		return false
	}
	e := page.Events[0].Event
	n := strconv.FormatInt(req.EventID, 10)
	key := ""
	switch {
	case e.Kind == "ended" && slices.Contains(e.RuleRef, trialRule):
		key = "EVENT.self_finish"
	case e.Source == "engine" && slices.Contains(e.RuleRef, "BGE:wire#control"):
		// The kernel sends "undone" only to the actor. Other seats can see
		// "changed" but that notice never identifies an actor.
		switch e.Kind {
		case "undone":
			key = "EVENT.self_undo"
		case "created":
			key = "EVENT.created"
		}
	}
	if key == "" {
		b.line("%s", o.line("EVENT.header", "{number}", n))
		o.event(b, "  ", e)
		return false
	}
	b.line("%s", o.line(key, "{number}", n))
	if key == "EVENT.self_finish" {
		if interactive {
			b.line("%s", o.line("RULE.more"))
		} else {
			b.line("  %s", o.ruleLink(ruleCommand(o.bookFor(trialRule), trialRule)))
		}
	}
	return true
}
