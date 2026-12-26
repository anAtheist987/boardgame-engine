package client

import (
	"strconv"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

// Menus use the same order and numbers as the underlying seat view.
// Labels are for reading only. The request is built from the offered path.
func (o Output) position(b *page, d wire.ViewData, menu, again bool) {
	b.lang = o.Lang
	if d.Privacy == "uncertified" {
		b.line("%s", o.line("PLAY.privacy"))
	}
	v := d.View
	prompts := v.Prompts
	v.Prompts = nil
	b.view(v)
	if !menu || !again && len(prompts)+len(d.Controls) == 0 {
		return
	}
	b.line("%s", o.line("TURN.question"))
	for i := range prompts {
		b.line("  %d. %s", i+1, o.line("TURN.decision"))
	}
	offset := len(prompts)
	if again {
		b.line("  1. %s", o.line("TURN.again"))
		offset++
	}
	for i, c := range d.Controls {
		key := "TURN.amend"
		if c.Kind == "undo" {
			key = "TURN.undo"
		}
		b.line("  %d. %s", offset+i+1, o.line(key))
	}
}

func (o Output) optionLabel(opt wire.Option, rev int64) string {
	if len(opt.Path) == 2 && len(opt.Path[0].IDs) == 1 && opt.Path[0].IDs[0] == "undo" && opt.Path[1].Number != nil {
		n := rev - *opt.Path[1].Number
		if n == 1 {
			return o.line("TURN.undo")
		}
		if n > 1 {
			return o.line("TURN.undo_many", "{count}", strconv.FormatInt(n, 10))
		}
	}
	return opt.Label
}

func (o Output) options(b *page, n wire.ActionNode, rev int64) {
	b.line("%s", o.line("TURN.question"))
	if n.Slot.Min != nil && n.Slot.Max != nil {
		b.line("%s", o.rangeText(n.Slot))
	}
	for i, opt := range n.Options {
		b.line("  %d. %s", i+1, o.moveLabel(n, opt, rev))
	}
	if n.Cursor != nil {
		b.line("%s", o.line("TURN.next_page"))
	}
}

func (o Output) event(b *page, prefix string, e wire.VisibleEvent) {
	var key string
	switch e.Kind {
	case "ended":
		key = "TURN.ended"
	case "created":
		key = "TURN.created"
	case "undone":
		key = "TURN.undone"
	case "ack":
		key = "TURN.ack"
	case "changed":
		key = "TURN.changed"
	}
	label := strings.ReplaceAll(e.Kind, "_", " ")
	if key != "" {
		label = o.line(key)
	}
	b.facts(prefix+label, e.Fields)
}

func (o Output) events(b *page, events []wire.StreamEvent, log bool, end string) {
	for _, e := range events {
		// The final status replaces a bare end notice. Keep any event with
		// actual results, and always show the original notices in the log.
		if end != "" && e.Event.Kind == "ended" && len(e.Event.Fields) == 0 {
			continue
		}
		prefix := ""
		if log {
			prefix = strconv.FormatInt(e.EventID, 10) + ". "
		}
		o.event(b, prefix, e.Event)
	}
	if end != "" {
		b.line("%s", end)
	}
	if len(events) > 0 {
		b.line("%s", o.line("TURN.why", "{number}", strconv.FormatInt(events[len(events)-1].EventID, 10)))
	} else if log {
		b.line("%s", o.line("TURN.empty"))
	}
}

func (o Output) preview(b *page, d wire.PreviewData) {
	b.line("%s", o.line("TURN.preview"))
	undo := false
	for _, e := range d.Events {
		switch e.Kind {
		case "ended":
			b.line("%s", o.line("TURN.preview_end"))
		case "undone":
			undo = true
			if d.Irreversible {
				b.line("%s", o.line("TURN.undo_final"))
			} else {
				b.line("%s", o.line("TURN.preview_undo"))
			}
		default:
			o.event(b, "  ", e)
		}
	}
	if d.Irreversible && !undo {
		b.line("%s", o.line("TURN.irreversible"))
	}
	if d.Stop != nil {
		b.line("%s", o.line("TURN.stop"))
	}
}

// Player reports never route through the wire transcript renderer.
// A caller can still explicitly request that representation with --details.
func (o Output) screen(r wire.Response) []byte {
	b := page{lang: o.Lang}
	if e := r.Reject; e != nil {
		b.paragraph(e.Message)
		for _, fix := range e.Fix {
			b.line("  %s", fix)
		}
		return b.Bytes()
	}
	switch d := r.Data.(type) {
	case wire.RuleData:
		o.rulePage(&b, d)
	case wire.GrepData:
		o.search(&b, d.Hits, nil, nil)
	case wire.WhyData:
		b.line("%s", o.line("RULE.missing"))
		o.rulings(&b, d.Rulings)
	case wire.ViewData:
		o.position(&b, d, true, false)
		if terminal(r) {
			o.Hint(&b, "TERMINAL.view_game_over")
		} else if len(d.View.Prompts) == 0 {
			o.Hint(&b, "WAIT.view_waiting_on_other")
		}
	case wire.LogData:
		o.events(&b, d.Events, true, "")
	case wire.WriteData:
		if terminal(r) {
			end := o.guidance("", "TERMINAL.view_game_over")
			o.events(&b, d.Events, false, end.What)
			for _, step := range end.Next {
				b.line("  %s", step)
			}
		} else {
			o.events(&b, d.Events, false, "")
		}
		o.position(&b, wire.ViewData{View: d.View}, true, false)
	case wire.ExpandData:
		o.options(&b, d.Node, r.Rev)
	case wire.PreviewData:
		o.preview(&b, d)
	case wire.WaitData:
		if d.TimedOut {
			o.Hint(&b, "WAIT.timeout")
		}
		o.position(&b, wire.ViewData{View: d.View}, true, false)
	default:
		// Administrative commands keep their full data and omit envelope metadata.
		b.data(d)
	}
	return b.Bytes()
}

func (o Output) rangeText(s wire.Slot) string {
	fields := []string{"{min}", strconv.FormatInt(*s.Min, 10), "{max}", strconv.FormatInt(*s.Max, 10)}
	if s.Step != nil {
		return o.line("PLAY.integer", append(fields, "{step}", strconv.FormatInt(*s.Step, 10))...)
	}
	text := o.line("PLAY.subset", fields...)
	if *s.Min == 0 {
		text += " " + o.line("PLAY.none")
	}
	return text
}
