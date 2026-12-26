package turn

import (
	"slices"
	"strings"
	"unicode"

	"bge.invalid/engine/kernel/wire"
)

const (
	findReads = 3000
	wordLimit = 80
	examples  = 5
)

// find lists the complete actions under the last menu whose text has every
// given word or phrase. It only filters what the engine's expansion offers.
func (s *shell) find(words []string) string {
	r, code := s.read(s.request("view"), 0)
	if code != "" {
		return code
	}
	s.localize(r.Data.(wire.ViewData).View, s.mem.Custom)
	at := s.mem.At
	if len(at) == 0 || !slices.ContainsFunc(r.Data.(wire.ViewData).View.Prompts, func(p wire.Prompt) bool {
		return basis(p) == basis(at[0].Prompt)
	}) {
		return "STALE_BASIS"
	}
	var parts []part
	found, reads, all := 0, findReads, true
search:
	for _, n := range at {
		n.Skip = 0
		st := s.expandAt(n.Prompt, n.Path, n.Label, false, r.Rev)
		p := part{at: n}
		for {
			v, ok := st.next()
			if !ok {
				break
			}
			if v.code != "" {
				st.stop()
				return v.code
			}
			if v.entry.action.Kind == "" {
				if reads--; reads < 0 {
					all = false
					break
				}
				continue
			}
			searchText := v.entry.text(0)
			if names := s.hooks().Names; names != nil {
				searchText += " " + names(v.entry.action)
			}
			if !matches(searchText, words) {
				continue
			}
			if found == menuLines {
				all = false
				break
			}
			found++
			p.lines = append(p.lines, shownLine{leaves: []entry{v.entry}})
		}
		st.stop()
		if len(p.lines) > 0 {
			parts = append(parts, p)
		}
		if !all {
			break search
		}
	}
	if found == 0 {
		if all {
			s.line(s.cfg.text("No option has all of these words.", "没有选项同时包含这些词。请减少关键词，再用 bge turn find 搜索。"))
		} else {
			s.line(s.cfg.text("Nothing found in the part searched. Open a branch first, then find.", "在已查范围内没找到符合条件的选项。请先用 bge turn show N 展开一个分支，再用 bge turn find 搜索。"))
		}
		return ""
	}
	// Keep the same place, so a second find can use other words.
	if code := s.emit(parts, r.Rev, found <= inline); code != "" {
		return code
	}
	s.mem.At = at
	if !all {
		s.line(s.cfg.text("The search stopped early. Add a word to narrow it.", "搜索已提前停止，仅列出部分结果。请多加关键词，用 bge turn find 缩小范围。"))
	}
	return ""
}

// matches needs whole words, so "1 regular" does not find "11 regular".
func matches(text string, words []string) bool {
	text = " " + spaced(text) + " "
	for _, w := range words {
		if w = strings.TrimSpace(spaced(w)); w == "" || !strings.Contains(text, " "+w+" ") {
			return false
		}
	}
	return true
}

func spaced(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}

// vocabulary returns the names that tell the options of a long list apart.
func (s *shell) vocabulary(lines []shownLine) []string {
	count := map[string]int{}
	total := 0
	for _, l := range lines {
		for _, e := range l.leaves {
			total++
			seen := map[string]bool{}
			for _, w := range strings.FieldsFunc(s.text(e, 0), func(r rune) bool { return strings.ContainsRune(" (),=[]", r) }) {
				if !seen[w] && strings.IndexFunc(w, unicode.IsDigit) < 0 {
					seen[w] = true
					count[w]++
				}
			}
		}
	}
	var out []string
	for w, n := range count {
		if n < total {
			out = append(out, w)
		}
	}
	slices.Sort(out)
	return out[:min(len(out), wordLimit)]
}
