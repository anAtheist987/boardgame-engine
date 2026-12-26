package play

import (
	"slices"

	"bge.invalid/engine/wire"
)

func (w *walker) walk(t turn, p wire.Path, depth int) []wire.Path {
	if depth > 64 {
		w.fail("depth-limit")
		return nil
	}
	r := w.req("expand", t.seat, t.basis)
	r.Path = p
	var options []wire.Option
	var node wire.ActionNode
	for {
		v := w.send("expand", r)
		d, ok := v.Data.(wire.ExpandData)
		if !ok {
			w.fail("prefix")
			return nil
		}
		node = d.Node
		w.Coverage["slot."+node.Slot.Kind]++
		w.Coverage["node."+node.Completeness]++
		if w.opts.Audit && node.Completeness == "paged" {
			w.send("repeat", r)
			bad := r
			invalid := "invalid"
			bad.Cursor = &invalid
			w.send("cursor", bad)
		}
		options = append(options, node.Options...)
		if len(options) > w.breadth {
			w.fail("breadth-limit")
			return nil
		}
		if node.Cursor == nil {
			break
		}
		if len(node.Options) == 0 || r.Cursor != nil && *node.Cursor == *r.Cursor {
			w.fail("cursor-loop")
			return nil
		}
		r.Cursor = node.Cursor
	}
	if node.Completeness == "ranged" {
		return w.ranged(t, p, node, depth)
	}
	if len(options) == 0 {
		w.fail("empty-node")
		return nil
	}
	if !w.opts.Audit {
		options = options[w.rng.IntN(len(options)):]
		options = options[:1]
	}
	var paths []wire.Path
	for _, o := range options {
		if o.Leaf {
			if w.opts.Audit {
				if !w.leaf(t, o.Path) {
					return nil
				}
			}
			paths = append(paths, o.Path)
		} else {
			paths = append(paths, w.walk(t, o.Path, depth+1)...)
			if w.Reason != "" {
				return nil
			}
		}
		if len(paths) > w.breadth {
			w.fail("breadth-limit")
			return nil
		}
	}
	return paths
}
func (w *walker) leaf(t turn, p wire.Path) bool {
	r := w.req("preview", t.seat, t.basis)
	r.Action = &wire.Action{Kind: p[0].IDs[0], Path: p}
	if !w.send("leaf", r).OK {
		return w.fail("leaf")
	}
	x := w.req("expand", t.seat, t.basis)
	x.Path = p
	if w.send("closed", x).ExitCode() != 2 {
		return w.fail("closed")
	}
	return true
}

// A ranged step carries no leaf bit. Test continuation, then try the
// complete action. Cross-slot constraints may reject a particular sample.
func (w *walker) ranged(t turn, p wire.Path, n wire.ActionNode, depth int) []wire.Path {
	s := n.Slot
	if s.Kind == "subset" && *s.Max > int64(len(n.Options)) {
		w.fail("subset-bounds")
		return nil
	}
	for range min(w.breadth, 32) {
		step := wire.Step{Name: s.Name}
		if s.Kind == "int" {
			value := *s.Min + *s.Step*w.rng.Int64N((*s.Max-*s.Min) / *s.Step + 1)
			step.Number = &value
		} else {
			size := int(*s.Min + w.rng.Int64N(*s.Max-*s.Min+1))
			indexes := w.rng.Perm(len(n.Options))[:size]
			slices.Sort(indexes)
			step.IDs = []string{}
			for _, i := range indexes {
				step.IDs = append(step.IDs, n.Options[i].ID)
			}
		}
		q := append(slices.Clone(p), step)
		x := w.req("expand", t.seat, t.basis)
		x.Path = q
		v := w.send("range", x)
		if v.OK {
			return w.walk(t, q, depth+1)
		}
		if v.ExitCode() != 2 {
			w.fail("range")
			return nil
		}
		r := w.req("preview", t.seat, t.basis)
		r.Action = &wire.Action{Kind: q[0].IDs[0], Path: q}
		v = w.send("sample", r)
		if v.OK {
			return []wire.Path{q}
		}
		if v.ExitCode() != 2 {
			w.fail("range")
			return nil
		}
	}
	w.fail("sample-limit")
	return nil
}
