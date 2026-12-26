package client

import (
	"strings"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/client/messages"
)

func (s *session) tell(key string) { s.say("%s", s.output.line(key)) }

func (s *session) display(r wire.Response, key string) {
	guided := s.output.guided(r, key)
	if !s.output.Plain {
		s.print(report(guided))
		return
	}
	s.lastRead = report(r)
	s.print(s.output.screen(guided))
}

func (s *session) present(auto bool) {
	open := auto && len(s.view.View.Prompts) == 1 && !s.gameOver
	var b page
	// Shared tables need an identity check before choosing. The private
	// trial has only one player and no hand-off between seats.
	if s.solo && !s.local {
		b.line("%s", s.output.line("TURN.self_match", "{match}", s.match))
	} else if !s.local {
		b.line("%s", s.output.line("TURN.seat", "{match}", s.match, "{seat}", s.seat))
	}
	if s.gameOver && s.lastWrite == nil {
		b.line("%s", messages.Lookup(s.output.Lang, "TERMINAL.play_game_over", nil).What)
	}
	s.output.position(&b, s.view, !open, s.local && s.gameOver)
	if b.Len() > 0 {
		s.print(b.Bytes())
	}
	if s.gameOver {
		// Leave the final position open for the log, details and any offered
		// controls. The same prompt works after a move and after a restart.
		return
	}
	if len(s.view.View.Prompts) == 0 {
		s.tell("PLAY.wait_turn")
	} else {
		s.cite(s.view.View.Prompts[0].RuleRef)
		if open {
			s.open(0)
		}
	}
}

func (s *session) onlyOne(input string, count int) bool {
	if _, ok := integer(input); ok && count == 1 && s.output.Plain {
		s.tell("TURN.only_one")
		return true
	}
	return false
}

func (s *session) caption() string {
	if s.pending != nil {
		return s.pending.label
	}
	if len(s.trail) > 0 {
		if opts := s.current().node.Options; len(opts) == 1 {
			return opts[0].Label
		}
		return ""
	}
	return s.lastChoice
}

// Details do not reissue a request. Preserve the exact preview and the
// current menu even when the player asks about a rule before confirming.
func (s *session) showDetails() {
	var b page
	b.line("Match %s  |  seat %s  |  revision %d", s.match, s.seat, s.rev)
	b.position(s.view)
	if len(s.trail) > 0 {
		b.node(s.current().node)
	}
	if s.pending != nil {
		b.Write(s.pending.review)
	}
	b.Write(s.lastWrite)
	b.Write(s.lastRead)
	s.print(b.Bytes())
}

func (s *session) previewChoice(c choice, d wire.PreviewData) {
	s.lastRead = nil
	var labels []string
	for _, p := range c.picks {
		labels = append(labels, p.display)
	}
	s.pending.label = strings.Join(labels, " / ")
	var b page
	if s.pending.label != "" {
		b.line("%s", s.pending.label)
	}
	s.output.preview(&b, d)
	s.print(b.Bytes())
}

func (s *session) played(r wire.Response, label string) {
	s.lastChoice = label
	var refs wire.Refs
	if r.Replayed {
		s.tell("TURN.replayed")
		// The current position, including whether play is over, comes only
		// from the refresh. Never use a replay to infer it.
		s.lastWrite = nil
	} else {
		s.lastWrite = report(r)
		d := r.Data.(wire.WriteData)
		var b page
		end := ""
		if terminal(r) {
			end = messages.Lookup(s.output.Lang, "TERMINAL.play_game_over", nil).What
		}
		s.output.events(&b, d.Events, false, end)
		if len(d.Events) > 0 {
			s.lastEvent = d.Events[len(d.Events)-1].EventID
			refs = d.Events[len(d.Events)-1].Event.RuleRef
		}
		s.print(b.Bytes())
	}
	s.refresh(true)
	if r.Replayed && s.rev == r.Rev && !s.done {
		s.lastWrite = report(r)
	}
	if s.gameOver && s.rev == r.Rev {
		s.cite(refs)
	}
}

func (s *session) keyHelp(more bool) string {
	if s.uncertain {
		return screenLines(s.output.Lang, "TURN.retry")
	}
	if more {
		keys := []string{"HELP.pages", "HELP.inspect", "HELP.changes", "HELP.details"}
		if !s.solo && !s.gameOver {
			keys = append(keys, "HELP.wait_seconds")
		}
		return screenLines(s.output.Lang, append(keys, "HELP.keys")...)
	}
	first := "HELP.play"
	switch {
	case s.pending != nil:
		first = "HELP.confirm_now"
	case s.gameOver && len(s.trail) == 0:
		first = "HELP.finished"
	case len(s.trail) == 0 && len(s.view.View.Prompts) == 0 && !s.solo:
		first = "PLAY.wait_turn"
	}
	return screenLines(s.output.Lang, first, "HELP.learn", "HELP.event", "HELP.controls")
}
