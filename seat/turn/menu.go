package turn

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

// A menu is one node of a decision. Small subtrees are listed in place.
// A large one is a single line that "show N" opens as the next menu.
const (
	branchLines = 8
	branchReads = 60
	menuLines   = 40
	rangeTries  = 400
	longList    = 1000
)

// node is the place a listing starts from. Skip counts lines already shown.
type node struct {
	Prompt wire.Prompt `json:"prompt"`
	Path   wire.Path   `json:"path"`
	Label  string      `json:"label"`
	Skip   int         `json:"skip"`
}

// shownLine is one printed line, holding a leaf, a numeric run or a branch.
type shownLine struct {
	expanded []shownLine
	leaves   []entry
	branch   *node
}

// lines walks one node in the server's order. It stops after want lines and
// reports whether more remain.
func (s *shell) lines(at node, rev int64, want int) ([]shownLine, bool, string) {
	var all []shownLine
	add := func(e entry) {
		if n := len(all); n > 0 && all[n-1].branch == nil {
			last := all[n-1].leaves
			if run([]entry{last[len(last)-1], e}, 0, func(x entry) entry { return x }) == 1 {
				all[n-1].leaves = append(last, e)
				return
			}
		}
		all = append(all, shownLine{leaves: []entry{e}})
	}
	q := s.request("expand")
	q.Basis, q.Path = basis(at.Prompt), at.Path
	for {
		r, code := s.read(q, rev)
		if code != "" {
			return nil, false, code
		}
		n := r.Data.(wire.ExpandData).Node
		// A subtree is listed in place if it is short, else it is one line.
		child := func(path wire.Path, label string, probe bool) string {
			c := node{Prompt: at.Prompt, Path: path, Label: label}
			var walk smallMenu
			leaves, more, code := s.leaves(c, probe, rev, &walk)
			if code != "" {
				return code
			}
			mark := len(all)
			var tail int
			if mark > 0 {
				tail = len(all[mark-1].leaves)
			}
			for _, e := range leaves {
				add(e)
			}
			if more || len(all)-mark > branchLines {
				var expanded []shownLine
				if !more && walk.small {
					expanded = walk.group(all[mark:], len(path))
				}
				all = all[:mark:mark]
				if mark > 0 {
					all[mark-1].leaves = all[mark-1].leaves[:tail:tail]
				}
				all = append(all, shownLine{branch: &c, expanded: expanded})
			}
			return ""
		}
		if n.Completeness == "ranged" {
			tried := 0
			for step := range steps(n) {
				if tried++; len(all) > want || tried > rangeTries {
					return all[:min(want, len(all))], true, ""
				}
				path := append(slices.Clone(at.Path), step)
				if code = child(path, s.hooks().option(n, wire.Option{Path: path}, at.Path, at.Label), true); code != "" {
					return nil, false, code
				}
			}
			return all[:min(want, len(all))], len(all) > want, ""
		}
		for _, o := range n.Options {
			if len(all) > want {
				return all[:want], true, ""
			}
			if len(o.Path) == 0 || len(o.Path[0].IDs) != 1 || o.Path[0].Name != "kind" {
				return nil, false, "PROVIDER_FAULT"
			}
			label := s.hooks().option(n, o, at.Path, at.Label)
			if o.Leaf {
				add(entry{at.Prompt, wire.Action{Kind: o.Path[0].IDs[0], Path: o.Path}, label})
			} else if code = child(o.Path, label, false); code != "" {
				return nil, false, code
			}
		}
		if n.Cursor == nil {
			if len(all) > want {
				return all[:want], true, ""
			}
			return all, false, ""
		}
		if q.Cursor != nil && *q.Cursor == *n.Cursor {
			return nil, false, "BAD_CURSOR"
		}
		q.Cursor = n.Cursor
	}
}

// leaves collects complete actions under one node within both limits. A
// probed node is a tried range value, which the rules may refuse.
func (s *shell) leaves(at node, probe bool, rev int64, walk *smallMenu) ([]entry, bool, string) {
	limit, reads := branchLines*8, branchReads
	st := s.expandAt(at.Prompt, at.Path, at.Label, probe, rev)
	defer st.stop()
	var out []entry
	for {
		v, ok := st.next()
		switch {
		case !ok:
			return out, false, ""
		case v.code != "":
			return nil, false, v.code
		case v.entry.action.Kind == "":
			if v.small {
				walk.small = true
			}
			if v.child != nil && walk.small {
				walk.children = append(walk.children, v.child)
			}
			if reads--; reads < 0 {
				return out, true, ""
			}
		case len(out) == limit:
			return out, true, ""
		default:
			out = append(out, v.entry)
		}
	}
}

type part struct {
	at    node
	lines []shownLine
	more  bool
	count int
	words []string
}

// menu prints one or more nodes and numbers everything on them.
func (s *shell) menu(at []node, rev int64) string {
	var parts []part
	limit := inline
	if s.hooks().Inline {
		limit = branchLines
	}
	total := 0
	for _, n := range at {
		l, more, code := s.lines(n, rev, n.Skip+menuLines)
		if code != "" {
			return code
		}
		// A lone branch asks the seat to open the only possible menu.
		if s.hooks().Inline && len(at) == 1 && n.Skip == 0 && !more && len(l) == 1 && l[0].branch != nil {
			if depth := len(l[0].branch.Path); depth <= len(n.Path) || depth > 64 {
				return "PROVIDER_FAULT"
			}
			return s.menu([]node{*l[0].branch}, rev)
		}
		p := part{at: n, more: more}
		flat := !slices.ContainsFunc(l, func(x shownLine) bool { return x.branch != nil })
		if more && flat && n.Skip == 0 && len(l) == menuLines {
			// A long flat list reads better as a few examples and the words
			// that tell its options apart.
			whole, _, code := s.lines(n, rev, longList)
			if code != "" {
				return code
			}
			p.count, p.words = len(whole), s.vocabulary(whole)
			l = l[:examples]
		}
		l = l[min(n.Skip, len(l)):]
		p.lines = l
		parts = append(parts, p)
	}
	if s.hooks().FirstSight != nil {
		openSmall(parts)
	}
	for _, p := range parts {
		if p.more || p.at.Skip > 0 {
			total = limit + 1
			break
		}
		for _, x := range p.lines {
			total += max(1, len(x.leaves))
		}
	}
	if code := s.emit(parts, rev, total <= limit); code != "" {
		return code
	}
	s.mem.At = at
	s.instructions()
	return ""
}

// Use the final addresses, including every leaf on a compressed line.
func (s *shell) instructions() {
	var acts, opens []string
	for i := 0; i < len(s.mem.Options); {
		branch := s.mem.Options[i].Branch != nil
		first := i + 1
		for i < len(s.mem.Options) && (s.mem.Options[i].Branch != nil) == branch {
			i++
		}
		nums := strconv.Itoa(first)
		if i > first {
			nums += "-" + strconv.Itoa(i)
		}
		if branch {
			opens = append(opens, nums)
		} else {
			acts = append(acts, nums)
		}
	}
	switch {
	case len(acts) > 0 && len(opens) > 0:
		s.line(s.cfg.text("Act: bge turn do N (%s) | Open: bge turn show N (%s)", "执行：bge turn do N（%s）| 展开：bge turn show N（%s）"), strings.Join(acts, ","), strings.Join(opens, ","))
	case len(acts) > 0:
		s.line(s.cfg.text("Run: bge turn do N", "执行：bge turn do N"))
	}
	if len(s.mem.Rest) > 0 {
		s.line(s.cfg.text("Run: bge turn more", "更多选项：bge turn more"))
	}
}

// emit numbers and prints prepared parts, replacing the previous options.
func (s *shell) emit(parts []part, rev int64, previews bool) string {
	s.mem.Options, s.mem.Rest = nil, nil
	s.listed = true
	for _, p := range parts {
		s.heading(p.at)
		for _, x := range p.lines {
			n := len(s.mem.Options) + 1
			if x.branch != nil {
				s.line(s.cfg.text("%d %s: open with bge turn show %d", "%d %s | 用 bge turn show %d 展开"), n, s.name(*x.branch, len(p.at.Path)), n)
				s.mem.Options = append(s.mem.Options, offered{Branch: x.branch})
				continue
			}
			for i, e := range x.leaves {
				if label := s.hooks().Label; label != nil {
					e.label = label(e.action, p.at.Label, e.label)
					x.leaves[i] = e
				}
				o := offered{Prompt: e.prompt, Action: e.action, Label: e.label}
				if s.zh != nil && p.at.Label != "" {
					e.label = strings.TrimPrefix(e.label, p.at.Label+" / ")
					x.leaves[i] = e
				}
				if previews {
					d, digest, code := s.preview(o, rev)
					if code != "" {
						return code
					}
					o.Seen = digest
					s.line("%d %s -> %s", n+i, s.text(e, len(p.at.Path)), s.hooks().effect(d))
				}
				s.mem.Options = append(s.mem.Options, o)
			}
			if !previews {
				s.line("%s", s.span(n, len(p.at.Path), x.leaves))
			}
		}
		if p.more {
			if p.count > 0 {
				s.line(s.cfg.text("There are at least %d options like these. Narrow them: bge turn find WORD... (for example a number and a name)", "同类选项至少有 %d 个。请用 bge turn find 关键词… 缩小范围（可同时写数字和名称）。"), p.count)
				s.line(s.cfg.text("words: %s", "关键词：%s"), strings.Join(p.words, " "))
			}
			next := p.at
			next.Skip += len(p.lines)
			s.mem.Rest = append(s.mem.Rest, next)
		}
	}
	return ""
}

// heading names the decision and its rules. A rule list is spelled out once
// and then recalled by its short name.
func (s *shell) heading(at node) {
	p := at.Prompt
	head := "decide " + basis(p) + " [" + strings.Join(p.Tags, ",") + "]"
	if s.zh != nil {
		tags := make([]string, len(p.Tags))
		for i, tag := range p.Tags {
			tags[i] = zhTag(tag)
		}
		head = "当前决策 " + basis(p) + " [" + strings.Join(tags, ",") + "]"
	}
	if len(at.Path) > 0 {
		head += " " + s.name(at, 0)
	}
	rules := strings.Join(p.RuleRef, " ")
	i := slices.Index(s.mem.Rules, rules)
	if i >= 0 && !s.cfg.Full {
		s.line(s.cfg.text("%s rules R%d", "%s 规则 R%d"), head, i+1)
		return
	}
	if i < 0 {
		i = len(s.mem.Rules)
		s.mem.Rules = append(s.mem.Rules, rules)
	}
	s.line(s.cfg.text("%s rules R%d: %s", "%s 规则 R%d：%s"), head, i+1, rules)
}

func (s *shell) name(at node, from int) string {
	return s.text(entry{at.Prompt, wire.Action{Kind: at.Path[0].IDs[0], Path: at.Path}, at.Label}, from)
}

// An opaque ID may have a place name only in its parent option's label.
// Keep that context through further choices, skipping IDs already in the path.
func carryLabel(path wire.Path, parent, child string) string {
	parent, _, _ = strings.Cut(parent, " [Provisional ")
	if parent == "" || parent == child {
		return child
	}
	for _, step := range path {
		if len(step.IDs) == 1 && plain(step.IDs[0]) == plain(parent) {
			return child
		}
	}
	if child == "" {
		return parent
	}
	return parent + " / " + child
}

// text is the option as a seat reads it. The label appears only when it says
// something the path does not. The first from steps are in the heading.
func (e entry) text(from int) string {
	out := e.action.Kind
	if from > 0 {
		out = ""
	}
	visible := []string{plain(out)}
	for _, step := range e.action.Path[max(1, from):] {
		v := strings.Join(step.IDs, ",")
		if step.Number != nil {
			v = strconv.FormatInt(*step.Number, 10)
		} else if v == "" {
			v = "none"
		}
		out += " " + step.Name + "=" + v
		visible = append(visible, plain(v))
	}
	label, _, _ := strings.Cut(e.label, " [Provisional ")
	if label != "" && !slices.Contains(visible, plain(label)) {
		out += " (" + label + ")"
	}
	return short(strings.TrimSpace(out))
}

func plain(s string) string {
	return strings.ToLower(strings.NewReplacer("_", " ", ".", " ").Replace(s))
}

var long = regexp.MustCompile(`[0-9a-f]{32}`)

// short trims content hashes for reading. Options are always addressed by
// number, so the full value is never retyped.
func short(s string) string {
	return long.ReplaceAllStringFunc(s, func(h string) string { return h[:6] })
}
