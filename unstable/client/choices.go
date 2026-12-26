package client

import (
	"crypto/rand"
	"reflect"
	"slices"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

// The trail holds only pages returned for this seat and revision. A page
// request repeats the prefix. Selecting an option replaces it in full.
type choice struct {
	basis, control string
	path           wire.Path
	node           wire.ActionNode
	pageNumber     int
	picks          []pick
}

// Captions are for review only. The server's replacement path is the
// entire input to the next expansion or preview, even for ambiguous labels.
type pick struct {
	page, number       int
	label, id, display string
}

func (c *choice) remember(i int, display string) {
	o := c.node.Options[i]
	c.picks = append(c.picks, pick{c.pageNumber, i + 1, o.Label, o.ID, display})
}

func (s *session) current() choice { return s.trail[len(s.trail)-1] }

func (s *session) open(i int) {
	prompts := s.view.View.Prompts
	var c choice
	if i < len(prompts) {
		c.basis = basis(prompts[i])
		s.cite(prompts[i].RuleRef)
	} else {
		control := s.view.Controls[i-len(prompts)]
		c.basis, c.control = control.Basis, control.Kind
	}
	s.trail = nil
	s.expand(c, wire.Path{}, nil, nil)
}

func (s *session) show() {
	c := s.current()
	s.cite(c.node.Slot.RuleRef)
	var b page
	if s.output.Plain {
		s.lastRead = nil
		s.output.options(&b, c.node, s.rev)
		if len(s.trail) > 1 {
			b.line("%s", s.output.line("TURN.back"))
		}
		s.print(b.Bytes())
		return
	}
	if len(s.trail) == 1 {
		kind := "prompt"
		if c.control != "" {
			kind = "control"
		}
		b.line("Opened %s %s. Choose an option below. Press b for prompts and controls.", kind, c.basis)
	} else {
		b.line("Basis    %s", c.basis)
	}
	if c.node.Completeness == "paged" {
		if c.node.Cursor != nil {
			b.line("Page %d  |  p next page", c.pageNumber)
		} else {
			b.line("Page %d  |  last page", c.pageNumber)
		}
	}
	if len(c.path) > 0 {
		b.line("Selected %s", describePath(c.path))
	}
	b.menuOptions(c.node)
	s.print(b.Bytes())
}

// Keep large menus scannable without renumbering or sorting. Factor only
// adjacent, identical typed prefixes. Never split or interpret a caption.
func (b *page) menuOptions(n wire.ActionNode) {
	if len(n.Options) <= 4 && !slices.ContainsFunc(n.Options, func(o wire.Option) bool { return len(o.ID) > 32 }) {
		b.node(n)
		return
	}
	b.slot(n)
	var last wire.Path
	for i, o := range n.Options {
		end := len(o.Path) - 1 // choice.valid checked every path
		prefix := o.Path[:end]
		if len(prefix) == 0 && len(last) > 0 {
			b.line("  At root")
		} else if len(prefix) > 0 && !reflect.DeepEqual(prefix, last) {
			b.line("  Under  %s", describePath(prefix))
		}
		last = prefix
		b.line("  %d. %s  %s  %q", i+1, describePath(o.Path[end:]), mode(o, n.Slot.Kind), o.Label)
	}
	b.line("Use d NUMBER for the option ID and full path, or d for all details.")
}

func (s *session) details(arg string) {
	if s.output.Plain && arg == "" {
		s.showDetails()
		return
	}
	if s.pending != nil && arg == "" {
		s.print(s.pending.review)
		return
	}
	if len(s.trail) == 0 || s.pending != nil {
		s.tell("PLAY.inspect_option")
		return
	}
	c := s.current()
	var b page
	b.line("Basis    %s  |  page %d", c.basis, c.pageNumber)
	if arg == "" {
		b.node(c.node)
	} else if i, ok := index(arg, len(c.node.Options)); ok {
		b.slot(c.node)
		b.option(i, c.node.Options[i], c.node.Slot.Kind)
	} else {
		s.tell("PLAY.details")
		return
	}
	s.print(b.Bytes())
}

func (s *session) back() {
	if s.pending != nil {
		if s.output.Plain && len(s.trail) == 1 && s.current().control == "undo" {
			s.menu()
			return
		}
		s.pending = nil
	} else if len(s.trail) > 0 {
		s.trail = s.trail[:len(s.trail)-1]
	}
	if len(s.trail) == 0 {
		s.menu()
	} else {
		s.show()
	}
}

func (s *session) choose(line string) {
	c := s.current()
	c.picks = slices.Clip(c.picks) // keep earlier pages unchanged on backtracking
	n := c.node
	if line == "p" || line == "n" || line == "next" {
		if n.Cursor == nil {
			s.tell("PLAY.last_page")
			return
		}
		s.expand(c, c.path, n.Cursor, nil)
		return
	}
	switch slot := n.Slot; slot.Kind {
	case "int", "subset":
		step, ok := ranged(n, line)
		if !ok {
			s.say("%s", s.output.rangeText(slot))
			return
		}
		// Subset hints have unique member IDs in server order. Numeric
		// input here indexes the page, never a numeric-looking label.
		next := 0
		for i, opt := range n.Options {
			if next < len(step.IDs) && opt.Path[len(opt.Path)-1].IDs[0] == step.IDs[next] {
				c.remember(i, opt.Label)
				next++
			}
		}
		s.preview(c, append(slices.Clone(c.path), step), true)
	default:
		i, ok := index(line, len(n.Options))
		if !ok {
			if s.onlyOne(line, len(n.Options)) {
				return
			}
			if s.output.Plain {
				msg := s.output.guidance("", "PLAY.invalid_choice_input")
				s.say("%s", msg.What)
				for _, step := range msg.Next {
					s.say("%s", step)
				}
			} else {
				s.hint("PLAY.invalid_choice_input")
			}
			return
		}
		opt := n.Options[i]
		c.remember(i, s.output.moveLabel(n, opt, s.rev))
		if opt.Leaf {
			s.preview(c, opt.Path, false)
		} else {
			s.expand(c, opt.Path, nil, nil)
		}
	}
}

func ranged(n wire.ActionNode, line string) (wire.Step, bool) {
	slot := n.Slot
	step := wire.Step{Name: slot.Name}
	if slot.Kind == "int" {
		x, ok := integer(line)
		step.Number = &x
		return step, ok && x >= *slot.Min && x <= *slot.Max && (x-*slot.Min)%*slot.Step == 0
	}
	selected := make([]bool, len(n.Options))
	if line != "none" {
		for _, part := range strings.Split(line, ",") {
			numbers := strings.Fields(part)
			if len(numbers) == 0 {
				return step, false
			}
			for _, number := range numbers {
				i, ok := index(number, len(n.Options))
				if !ok || selected[i] {
					return step, false
				}
				selected[i] = true
			}
		}
	}
	step.IDs = []string{}
	for i, opt := range n.Options {
		if selected[i] {
			step.IDs = append(step.IDs, opt.Path[len(opt.Path)-1].IDs[0])
		}
	}
	count := int64(len(step.IDs))
	return step, count >= *slot.Min && count <= *slot.Max
}

func kindMatches(kind, control string) bool {
	if control != "" {
		return kind == control
	}
	switch kind {
	case "undo", "amend":
		return false
	case "draft.add", "draft.remove", "draft.seal":
		return true
	}
	return !strings.HasPrefix(kind, "draft.") && !strings.HasPrefix(kind, "ctl.")
}

// The wire decoder validates slot shape and IDs. Check the relationships
// it cannot see without the requested prefix and the offered control.
func (c choice) valid() bool {
	n, prefix := c.node, c.path
	slot := n.Slot
	if len(prefix) == 0 && (slot.Name != "kind" || slot.Kind != "enum") {
		return false
	}
	switch slot.Kind {
	case "int":
		return slot.Min != nil && slot.Max != nil && slot.Step != nil && *slot.Step > 0
	case "subset":
		if slot.Min == nil || slot.Max == nil || *slot.Max > int64(len(n.Options)) {
			return false
		}
	case "enum", "entity", "space":
		if len(n.Options) == 0 {
			return false
		}
	default:
		return false
	}
	seen := make(map[string]bool)
	for _, o := range n.Options {
		p := o.Path
		if len(p) <= len(prefix) || len(prefix) > 0 && !reflect.DeepEqual(p[:len(prefix)], prefix) ||
			p[0].Name != "kind" || len(p[0].IDs) != 1 || !kindMatches(p[0].IDs[0], c.control) {
			return false
		}
		step := p[len(prefix)]
		if step.Name != slot.Name || len(step.IDs) != 1 || step.Number != nil {
			return false
		}
		if slot.Kind == "subset" {
			id := step.IDs[0]
			if seen[id] || len(p) != len(prefix)+1 || o.Leaf {
				return false
			}
			seen[id] = true
		}
	}
	return true
}

func (s *session) expand(c choice, path wire.Path, cursor *string, rejected *wire.Response) {
	req := s.request("expand")
	req.Basis, req.Path, req.Cursor = c.basis, path, cursor
	r := s.exchange(req)
	if rejected != nil && !r.OK && r.ExitCode() == wire.ExitRejected && r.Rev <= s.rev {
		// Neither a leaf nor a prefix. Keep the preview's cited correction.
		s.accepted(*rejected)
		return
	}
	if !s.accepted(r) {
		return
	}
	c.path, c.node = path, r.Data.(wire.ExpandData).Node
	if cursor == nil {
		c.pageNumber = 1
	} else {
		c.pageNumber++
	}
	if !c.valid() {
		s.fail(wire.Failure("PROVIDER_FAULT"))
		return
	}
	s.trail = append(s.trail, c)
	// A single offered undo target needs only a preview and confirmation.
	// Never choose a target on the player's behalf when there is a range.
	if s.output.Plain && c.control == "undo" && c.node.Completeness == "exact" && len(c.node.Options) == 1 && c.node.Options[0].Leaf {
		s.choose("1")
		return
	}
	s.show()
}

func (s *session) preview(c choice, path wire.Path, ranged bool) {
	action := &wire.Action{Kind: path[0].IDs[0], Path: path}
	req := s.request("preview")
	req.Basis, req.Action = c.basis, action
	// In particular, reject malformed draft, amend and undo shapes before
	// exposing a confirmation or interpreting the target of an undo.
	raw, err := wire.Canonical(req)
	checked, decodeErr := wire.DecodeRequest(raw)
	if err != nil || decodeErr != nil {
		s.fail(wire.Failure("PROVIDER_FAULT"))
		return
	}
	write := s.request("commit")
	write.Basis, write.CommandID, write.Action = c.basis, rand.Text(), action
	switch action.Kind {
	case "draft.add", "draft.remove", "draft.seal":
		write.Cmd = "draft"
	case "undo":
		write.Cmd, write.To, write.Action = "undo", path[1].Number, nil
	}
	packet, err := wire.Canonical(write)
	if err != nil || len(packet) > wire.MaxRequestBytes {
		s.fail(wire.Failure("PROVIDER_FAULT"))
		return
	}
	r := s.exchange(checked)
	// Ranged slots carry no leaf bit. Only the authority knows whether the
	// supplied value completes a move or opens a further slot.
	if ranged && !r.OK && r.ExitCode() == wire.ExitRejected && r.Rev <= s.rev && action.Kind != "undo" {
		s.expand(c, path, nil, &r)
		return
	}
	if !s.accepted(r) {
		return
	}
	d := r.Data.(wire.PreviewData)
	if d.Stop != nil {
		s.cite(d.Stop.RuleRef)
	} else if len(d.Events) != 0 {
		s.cite(d.Events[0].RuleRef)
	}
	var b page
	b.data(d)
	for _, p := range c.picks {
		b.line("Picked   page %d #%d  %q  (%s)", p.page, p.number, p.label, p.id)
	}
	b.line("Proposed move  %s  (%s)", describePath(path), c.basis)
	s.pending = &confirmation{packet: packet, review: b.Bytes()}
	if s.output.Plain {
		s.previewChoice(c, d)
	} else {
		s.print(b.Bytes())
	}
}

func (s *session) submit() {
	// Decode afresh for every attempt so even a handler that mutates the
	// request cannot change the bytes retained for a retry.
	req, err := wire.DecodeRequest(s.pending.packet)
	if err != nil || !req.IsWrite() {
		s.fail(wire.Failure("INTERNAL"))
		return
	}
	r := s.exchange(req)
	if !r.OK && (r.Reject.Code == "OUTCOME_UNKNOWN" ||
		s.uncertain && (r.ExitCode() == wire.ExitInternal || r.ExitCode() == wire.ExitNotYours)) {
		s.uncertain = true
		if !s.output.Plain {
			s.say("OUTCOME_UNKNOWN. Your move may already be committed.")
		}
		if !r.OK && r.ExitCode() == wire.ExitNotYours {
			s.done = true
		}
		return
	}
	choiceLabel := s.pending.label
	s.pending, s.uncertain = nil, false
	if !r.OK {
		s.accepted(r)
		return
	}
	// Never use the view in a replay for the next decision.
	s.rev = r.Rev
	if s.output.Plain {
		s.played(r, choiceLabel)
		return
	}
	label := "Receipt"
	if r.Replayed {
		label = "Receipt replayed"
	}
	s.say("%s  %s at revision %d, events %d-%d", label, r.Receipt.CommandID, r.Rev, r.Receipt.Events[0], r.Receipt.Events[1])
	if !r.Replayed {
		var b page
		d := r.Data.(wire.WriteData)
		b.stream(d.Events)
		if terminal(r) && s.local {
			s.print(b.Bytes())
			s.say("Enter why %d to explain the last event.", r.Receipt.Events[1])
			s.refresh(false)
			return
		}
		if terminal(r) {
			b.view(d.View)
			b.line("Game over (terminal).")
			s.done = true
		}
		s.print(b.Bytes())
		if s.done {
			return
		}
	}
	s.refresh(true)
	if s.gameOver && !s.local {
		s.done = true // same completion as a first-time terminal write
	}
}
