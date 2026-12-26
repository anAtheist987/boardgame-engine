package actiontree

import (
	"strconv"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

func badCursor() *wire.Reject { return wire.Failure("BAD_CURSOR").Reject }

// A cursor carries a page boundary and a digest of its complete binding.
// It confers no authority. Recompute the node even for a valid binding.
func (t Tree) cursor(prefix wire.Path, offset int) string {
	pathHash, err := wire.Digest(prefix)
	if err != nil {
		return ""
	}
	start := strconv.Itoa(offset)
	binding, err := wire.Digest([]string{"page-v1", t.Seat, t.Basis, pathHash, t.Order, start})
	if err != nil {
		return ""
	}
	return start + "." + binding
}

// Expand returns full replacement paths. Resend the same prefix with Cursor
// for the next page. The root is nil or an empty wire.Path.
func (t Tree) Expand(seat wire.ID, basis string, prefix wire.Path, cursor *string) (wire.ActionNode, *wire.Reject) {
	var zero wire.ActionNode
	if r := t.check(seat, basis); r != nil {
		return zero, r
	}
	offset := 0
	if cursor != nil {
		raw, _, ok := strings.Cut(*cursor, ".")
		n, err := strconv.Atoi(raw)
		if !ok || err != nil || n <= 0 || n%PageSize != 0 || t.cursor(prefix, n) != *cursor {
			return zero, badCursor()
		}
		offset = n
	}
	b, r := t.walk(prefix, nil)
	if r != nil {
		return zero, r
	}
	node := wire.ActionNode{Slot: b.Slot, Options: []wire.Option{}}
	switch b.Slot.Kind {
	case "int", "subset":
		if cursor != nil {
			return zero, badCursor()
		}
		node.Completeness = "ranged"
		if b.Slot.Kind == "int" {
			count := (*b.Slot.Max-*b.Slot.Min) / *b.Slot.Step + 1
			if count <= wire.MaxInt {
				node.Total = &count
			}
		} else {
			for _, c := range b.Choices {
				node.Options = append(node.Options, option(prefix, b.Slot, c))
			}
		}
		return node, nil
	}
	if offset >= b.Count {
		return zero, badCursor()
	}
	total := int64(b.Count)
	node.Total = &total
	node.Completeness = "exact"
	if b.Count > PageSize {
		node.Completeness = "paged"
		if b.Count-offset > PageSize {
			token := t.cursor(prefix, offset+PageSize)
			if token == "" {
				return zero, fault()
			}
			node.Cursor = &token
		}
	}
	var roots []edge
	var prev string
	if offset > 0 {
		prev = b.At(offset - 1).ID
	}
	for i := offset; i < offset+min(PageSize, b.Count-offset); i++ {
		c := b.At(i)
		if !validChoice(c) || prev >= c.ID {
			return zero, fault()
		}
		prev = c.ID
		e, r := t.child(prefix, b.Slot, c)
		if r != nil {
			return zero, r
		}
		node.Options = append(node.Options, e.opt)
		if len(prefix) == 0 && b.Count <= PageSize {
			roots = append(roots, e)
		}
	}
	if len(roots) > 0 {
		flat, r := t.flatten(roots)
		if r != nil {
			return zero, r
		}
		if flat != nil {
			node.Options = flat
			total = int64(len(flat))
		}
	}
	return node, nil
}

func option(prefix wire.Path, s wire.Slot, c Choice) wire.Option {
	path := append(copyPath(prefix), wire.Step{Name: s.Name, IDs: []wire.ID{c.ID}})
	return wire.Option{ID: c.ID, Label: c.Label, Path: path}
}

type edge struct {
	opt  wire.Option
	next *Branch
}

func (t Tree) child(prefix wire.Path, s wire.Slot, c Choice) (edge, *wire.Reject) {
	opt := option(prefix, s, c)
	next, r := t.next(opt.Path)
	// A rejected discrete continuation is a broken provider guarantee.
	if r != nil {
		return edge{}, fault()
	}
	opt.Leaf = next == nil
	return edge{opt, next}, nil
}

// flatten keeps a lower bound on leaves. Each unfinished edge accounts for
// at least one leaf. Ranges may have arbitrary cross-slot constraints and
// therefore supply no discrete proof. Limit speculative work on long unary
// chains too. An inconclusive proof leaves the original node intact.
func (t Tree) flatten(roots []edge) ([]wire.Option, *wire.Reject) {
	const probeLimit = PageSize * PageSize
	pending := roots
	var leaves []wire.Option
	probes := len(roots)
	for len(pending) > 0 {
		e := pending[0]
		pending = pending[1:]
		b := e.next
		if b == nil {
			leaves = append(leaves, e.opt)
			continue
		}
		if b.Slot.Kind == "int" || b.Slot.Kind == "subset" || b.Count > PageSize-len(leaves)-len(pending) || probes+b.Count > probeLimit {
			return nil, nil
		}
		probes += b.Count
		children := make([]edge, 0, b.Count)
		var prev string
		for i := 0; i < b.Count; i++ {
			c := b.At(i)
			if !validChoice(c) || prev >= c.ID {
				return nil, fault()
			}
			prev = c.ID
			child, r := t.child(e.opt.Path, b.Slot, c)
			if r != nil {
				return nil, r
			}
			child.opt.Label = e.opt.Label + " / " + child.opt.Label
			children = append(children, child)
		}
		pending = append(children, pending...)
	}
	// Complete paths are stable identifiers even when final IDs repeat.
	if probes > len(roots) {
		for i := range leaves {
			id, err := wire.Digest(leaves[i].Path)
			if err != nil {
				return nil, fault()
			}
			leaves[i].ID = id
		}
	}
	return leaves, nil
}
