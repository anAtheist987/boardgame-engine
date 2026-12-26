package turn

import (
	"slices"
	"strconv"
	"strings"
	"unicode"

	"bge.invalid/engine/kernel/wire"
)

const (
	noteCount = 12
	noteRunes = 240
)

// note edits the seat's private notebook. It stays in this directory, is
// never sent to the host and survives a context reset or a takeover.
func (s *shell) note(args []string) string {
	if len(args) == 2 && args[0] == "drop" {
		n, _ := strconv.Atoi(args[1])
		if n < 1 || n > len(s.mem.Notes) {
			return "USAGE"
		}
		s.mem.Notes = slices.Delete(s.mem.Notes, n-1, n)
	} else if len(args) > 0 {
		text := strings.Join(strings.FieldsFunc(strings.Join(args, " "), unicode.IsControl), " ")
		if text = strings.TrimSpace(text); text == "" || len([]rune(text)) > noteRunes {
			s.line(s.cfg.text("A note is 1 to %d characters.", "每条笔记限 1 到 %d 字。"), noteRunes)
			return "USAGE"
		}
		if len(s.mem.Notes) == noteCount {
			s.line(s.cfg.text("You have %d notes. Drop one first: bge turn note drop N", "笔记已达 %d 条上限。请先用 bge turn note drop N 删除一条。"), noteCount)
			return "USAGE"
		}
		s.mem.Notes = append(s.mem.Notes, text)
	}
	s.notes(true)
	return ""
}

func (s *shell) notes(explicit bool) {
	if len(s.mem.Notes) == 0 {
		if !s.mem.Reminded {
			s.line(s.cfg.text("You have no notes. Keep your plan with: bge turn note TEXT", "还没有笔记。可用 bge turn note 内容 记下计划。"))
			s.mem.Reminded = true
		} else if explicit {
			s.line(s.cfg.text("You have no notes.", "还没有笔记。"))
		}
		return
	}
	s.line(s.cfg.text("Your notes:", "笔记："))
	for i, n := range s.mem.Notes {
		s.line("  %d. %s", i+1, n)
	}
}

func (s *shell) brief(v wire.View, phase string, explicit bool) {
	h := s.hooks()
	if explicit {
		// A report can be the first command at a seat.
		h = s.cfg.Hooks
		if h.Match != nil && !h.Match(v) {
			h = Hooks{}
		}
	}
	lang := h.language(s.cfg.Lang)
	var lines []string
	// Setup may finish without changing phase. Retry until the title is ready.
	if h.Intro != nil && !s.mem.Intro && (!explicit || s.cfg.Full) {
		lines = h.Intro(v, s.cfg.Seat, lang)
		s.mem.Intro = len(lines) > 0
		if s.mem.Intro && h.Help != "" {
			lines = append(lines, h.Help)
		}
	}
	if !explicit {
		if s.mem.Phase == phase && len(lines) == 0 {
			return
		}
		s.mem.Phase = phase
	}
	if h.Situation != nil {
		lines = append(lines, h.Situation(v, s.cfg.Seat, lang)...)
	} else if s.cfg.Situation != nil {
		lines = append(lines, s.cfg.Situation(v, s.cfg.Seat)...)
	}
	if len(lines) > 0 {
		s.line(s.cfg.text("Situation:", "局势："))
		for _, l := range lines {
			s.line("  %s", l)
		}
	}
	s.notes(explicit)
}
