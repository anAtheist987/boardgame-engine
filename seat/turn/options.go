package turn

import (
	"encoding/json"
	"iter"
	"slices"
	"strconv"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

type option struct {
	N     int    `json:"n"`
	Basis string `json:"basis,omitempty"`
	Path  string `json:"path"`
	Label string `json:"label,omitempty"`
}

type entry struct {
	prompt wire.Prompt
	action wire.Action
	label  string
}

func basis(p wire.Prompt) string { return p.ID + "@" + strconv.FormatInt(p.Ver, 10) }

func (e entry) display(n int, multiple bool) option {
	o := option{N: n, Label: e.label, Path: e.action.Kind}
	if multiple {
		o.Basis = basis(e.prompt)
	}
	for _, step := range e.action.Path[1:] {
		v := "[" + strings.Join(step.IDs, ",") + "]"
		if step.Number != nil {
			v = strconv.FormatInt(*step.Number, 10)
		}
		o.Path += " " + step.Name + "=" + v
	}
	return o
}

// Yield between reads as well as leaves. This bounds work even when
// cross-slot constraints reject many combinations. Pull preserves the
// exact prefix and cursor for "more" without materializing a large tree.
type item struct {
	// A read can also describe the first two levels of a bounded walk.
	// The shell uses these to expose a small menu without reading it twice.
	small bool
	child *node
	entry entry
	code  string
}
type stream struct {
	next func() (item, bool)
	stop func()
	held *item
}

func (s *Session) page(out *reply) string {
	m := s.menu

	m.options = nil
	out.Result, out.Prompts = "prompt", m.view.View.Prompts
	used := 2
	for work := 0; work < 128 && len(m.streams) > 0; work++ {
		st := m.streams[0]
		var v item
		if st.held != nil {
			v = *st.held
			st.held = nil
		} else {
			got, ok := st.next()
			if !ok {
				st.stop()
				m.streams = m.streams[1:]
				continue
			}
			v = got
		}
		if v.code != "" {
			return v.code
		}
		if v.entry.action.Kind != "" {
			opt := v.entry.display(s.serial+1, len(out.Prompts) > 1)
			b, _ := json.Marshal(opt)
			if len(out.Options) > 0 {
				used++
			}
			if used+len(b) > s.cfg.OptionBytes {
				if len(out.Options) == 0 {
					return "OPTION_TOO_LARGE"
				}
				st.held = &v
				break
			}
			used += len(b)
			s.serial++
			out.Options = append(out.Options, opt)
			m.options = append(m.options, v.entry)
		}
		// Share the budget across all owned prompts.
		m.streams = append(m.streams[1:], st)
	}
	out.More = len(m.streams) > 0
	if _, code := s.status(m.rev); code != "" {
		return code
	}
	return ""
}

func (s *Session) expand(p wire.Prompt, rev int64) *stream {
	return s.walkOptions(p, wire.Path{}, "", false, rev, nil)
}

// expandAt walks the subtree under one legal prefix.
func (s *shell) expandAt(p wire.Prompt, from wire.Path, label string, probe bool, rev int64) *stream {
	h := s.hooks()
	return s.walkOptions(p, from, label, probe, rev, &h)
}

// Keep the original leaf labels in the JSON loop. Only the text shell
// combines labels from multiple levels.
func (s *Session) walkOptions(p wire.Prompt, from wire.Path, label string, probe bool, rev int64, hooks *Hooks) *stream {
	next, stop := iter.Pull(func(yield func(item) bool) {
		fail := func(code string) bool { yield(item{code: code}); return false }
		var walk func(wire.Path, string, bool) bool
		walk = func(path wire.Path, label string, probe bool) bool {
			if len(path) > 64 {
				return fail("PROVIDER_FAULT")
			}
			q := s.request("expand")
			q.Basis, q.Path = basis(p), path
			for {
				r, code := s.read(q, rev)
				if code != "" {
					if !probe || !pathRejection(code) && !complete(code) && (hooks == nil || code != hooks.CompleteCode) {
						return fail(code)
					}
					// Ranges carry no leaf bit. Only a successful pure preview
					// establishes that this rejected prefix is a complete action.
					if !yield(item{}) {
						return false
					}
					a := wire.Action{Kind: path[0].IDs[0], Path: path}
					check := s.request("preview")
					check.Basis, check.Action = q.Basis, &a
					_, code = s.read(check, rev)
					if code != "" {
						if pathRejection(code) {
							return yield(item{})
						}
						return fail(code)
					}
					return yield(item{entry: entry{p, a, label}})
				}
				n := r.Data.(wire.ExpandData).Node
				var read item
				if hooks != nil && hooks.FirstSight != nil && q.Cursor == nil {
					if len(path) == len(from) {
						read.small = n.Completeness == "exact" && n.Cursor == nil && len(n.Options) <= branchLines
					} else if len(path) == len(from)+1 {
						read.child = &node{Prompt: p, Path: path, Label: label}
					}
				}
				if !yield(read) {
					return false
				}
				if n.Completeness == "ranged" {
					if len(path) == 0 {
						return fail("PROVIDER_FAULT")
					}
					for step := range steps(n) {
						next := append(slices.Clip(path), step)
						child := label
						if hooks != nil {
							child = hooks.option(n, wire.Option{Path: next}, path, label)
						}
						if !walk(next, child, true) {
							return false
						}
					}
					return true
				}
				for _, o := range n.Options {
					if len(o.Path) == 0 || len(o.Path[0].IDs) != 1 || o.Path[0].Name != "kind" {
						return fail("PROVIDER_FAULT")
					}
					child := o.Label
					if hooks != nil {
						child = hooks.option(n, o, path, label)
					}
					if !o.Leaf {
						if !walk(o.Path, child, false) {
							return false
						}
						continue
					}
					a := wire.Action{Kind: o.Path[0].IDs[0], Path: o.Path}
					if !yield(item{entry: entry{p, a, child}}) {
						return false
					}
				}
				if n.Cursor == nil {
					return true
				}
				if q.Cursor != nil && *q.Cursor == *n.Cursor {
					return fail("BAD_CURSOR")
				}
				q.Cursor = n.Cursor
			}
		}
		walk(from, label, probe)
	})
	return &stream{next: next, stop: stop}
}

// complete reports a title that refuses to expand past a finished action.
// The preview that follows decides whether the action is really legal. This
// is never a reason to accept a rejected write.
func complete(code string) bool {
	return code[strings.LastIndexByte(code, '.')+1:] == "ACTION_COMPLETE"
}

func pathRejection(code string) bool {
	// Titles may prefix the category with their own ruling names.
	last := code[strings.LastIndexByte(code, '.')+1:]
	return last == "ILLEGAL_PATH" || last == "ILLEGAL_PREFIX" || last == "ILLEGAL_ACTION"
}

// Generate ordered combinations lazily, including the empty subset.
func steps(n wire.ActionNode) iter.Seq[wire.Step] {
	return func(yield func(wire.Step) bool) {
		slot := n.Slot
		if slot.Kind == "int" {
			for v := *slot.Min; v <= *slot.Max; v += *slot.Step {
				value := v
				if !yield(wire.Step{Name: slot.Name, Number: &value}) {
					return
				}
			}
			return
		}
		count := len(n.Options)
		for k := int(*slot.Min); k <= min(count, int(*slot.Max)); k++ {
			idx := make([]int, k)
			for i := range idx {
				idx[i] = i
			}
			for {
				ids := make([]string, k)
				for i, j := range idx {
					ids[i] = n.Options[j].ID
				}
				if !yield(wire.Step{Name: slot.Name, IDs: ids}) {
					return
				}
				i := k - 1
				for i >= 0 && idx[i] == count-k+i {
					i--
				}
				if i < 0 {
					break
				}
				idx[i]++
				for j := i + 1; j < k; j++ {
					idx[j] = idx[j-1] + 1
				}
			}
		}
	}
}
