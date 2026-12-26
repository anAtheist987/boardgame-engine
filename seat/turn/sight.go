package turn

import (
	"encoding/json"
	"os"
	"strings"
	"unicode/utf8"

	"bge.invalid/engine/kernel/wire"
)

const (
	cardLimit = 6
	cardChars = 900
)

// Lookup handles a title's offline command. A successful card lookup also
// counts as an explanation in this private seat directory. Never recover,
// replace or dispatch a pending move to answer a glossary question.
func (c ShellConfig) Lookup(words []string) []string {
	if c.Hooks.Command == nil {
		return nil
	}
	lines := c.Hooks.Command(words, c.Lang)
	if len(words) < 2 || words[0] != "card" || c.Hooks.FirstSight == nil || len(lines) == 0 || c.Dir == "" {
		return lines
	}
	s := shell{cfg: c}
	raw, err := os.ReadFile(s.path())
	switch {
	case os.IsNotExist(err) && wire.ValidID(c.Match) && wire.ValidID(c.Seat):
		s.mem.Match, s.mem.Seat = c.Match, c.Seat
	case err != nil || json.Unmarshal(raw, &s.mem) != nil || s.mem.Pending != nil ||
		c.Match != "" && c.Match != s.mem.Match || c.Seat != "" && c.Seat != s.mem.Seat ||
		s.mem.Rev != 0 && s.hooks().FirstSight == nil:
		return lines
	}
	// The title may accept aliases. Its printed heading identifies the
	// same entry regardless of the spelling of the lookup.
	s.remember(lines[0])
	s.save() // A read-only directory must not disable offline help.
	return lines
}

func (s *shell) remember(key string) {
	if s.mem.Explained == nil {
		s.mem.Explained = make(map[string]bool)
	}
	s.mem.Explained[key] = true
}

func (s *shell) explain() {
	if s.cfg.Hooks.FirstSight == nil {
		return
	}
	h := s.hooks()
	if len(s.sightView.Entities) != 0 {
		h = s.cfg.Hooks.selected(s.cfg.Hooks.Match == nil || s.cfg.Hooks.Match(s.sightView))
	} else if !s.listed && len(s.sightPaths) == 0 {
		return
	}
	if h.FirstSight == nil || h.Command == nil {
		return
	}
	if s.listed {
		for _, o := range s.mem.Options {
			path := o.Action.Path
			if o.Branch != nil {
				path = o.Branch.Path
			}
			s.sightPaths = append(s.sightPaths, path)
		}
	}
	lang := h.language(s.cfg.Lang)
	names := h.FirstSight(s.sightView, s.cfg.Seat, lang, s.sightPaths, s.out.String())
	header := "new:"
	if lang == "zh" {
		header = "初见："
	}
	// Reserve the short lookups first. Replace each with its complete
	// text in priority order, never clipping a rule or its warning.
	type card struct{ name, heading, body, hint string }
	var cards []card
	left := cardChars - utf8.RuneCountInString(header) - 1
	offered := map[string]bool{}
	for _, name := range names {
		if name == "" || offered[name] || s.mem.Explained[name] {
			continue
		}
		offered[name] = true
		lines := h.Command([]string{"card", name}, lang)
		if len(lines) == 0 || s.mem.Explained[lines[0]] {
			continue
		}
		hint := "card " + name
		size := utf8.RuneCountInString(hint) + 1
		if size <= left {
			cards = append(cards, card{name, lines[0], strings.Join(lines, "\n"), hint})
			left -= size
		}
	}
	if len(cards) == 0 {
		return
	}
	s.line("%s", header)
	var hints []string
	count := 0
	for _, c := range cards {
		extra := utf8.RuneCountInString(c.body) - utf8.RuneCountInString(c.hint)
		if count == cardLimit || extra > left {
			hints = append(hints, c.hint)
			continue
		}
		s.line("%s", c.body)
		left -= extra
		count++
		s.remember(c.name)
		s.remember(c.heading)
	}
	for _, hint := range hints {
		s.line("%s", hint)
	}
}
