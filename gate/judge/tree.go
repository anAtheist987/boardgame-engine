package judge

import (
	"math/big"
	"slices"

	"bge.invalid/engine/wire"
)

type pages struct {
	slot  wire.Slot
	total *int64
	ids   map[string]bool
	last  string
	next  *string
}
type tree struct {
	pending, leaves, closed, legal map[string]bool
	page                           map[string]*pages
	repeat                         map[string]string
	cursors                        map[string]int
	ranges                         map[string]wire.ActionNode
	samples                        map[string]bool
}

func newTree() *tree {
	return &tree{
		pending: map[string]bool{}, leaves: map[string]bool{}, closed: map[string]bool{}, legal: map[string]bool{},
		page: map[string]*pages{}, repeat: map[string]string{}, cursors: map[string]int{}, ranges: map[string]wire.ActionNode{}, samples: map[string]bool{},
	}
}
func pathKey(q wire.Request, p wire.Path) string { return q.Seat + "/" + q.Basis + "/" + canon(p) }
func (t *tree) offer(seat, basis string) {
	t.pending[pathKey(wire.Request{Seat: seat, Basis: basis}, nil)] = true
}
func (t *tree) complete() bool {
	return len(t.pending)+len(t.leaves)+len(t.closed)+len(t.page)+len(t.repeat)+len(t.cursors)+len(t.ranges) == 0
}
func (t *tree) check(role string, q wire.Request, v wire.Response) string {
	k := pathKey(q, q.Path)
	switch role {
	case "leaf", "sample":
		if q.Cmd != "preview" {
			return "leaf"
		}
		key := pathKey(q, q.Action.Path)
		if role == "leaf" {
			if !v.OK || !t.leaves[key] {
				return "offered-rejected"
			}
			delete(t.leaves, key)
			t.closed[key] = true
		} else {
			if !t.samples[key] {
				return "range"
			}
			if v.ExitCode() == 2 {
				return ""
			}
			if !v.OK {
				return "range"
			}
			delete(t.ranges, pathKey(q, q.Action.Path[:len(q.Action.Path)-1]))
		}
		t.legal[key] = true
		return ""
	case "closed":
		if !t.closed[k] || v.ExitCode() != 2 {
			return "leaf-expand"
		}
		delete(t.closed, k)
		return ""
	case "repeat":
		if t.repeat[canon(q)] != canon(v) {
			return "cursor-stability"
		}
		delete(t.repeat, canon(q))
		return ""
	case "cursor":
		if t.cursors[k] < 1 || v.ExitCode() != 2 || v.Reject.Code != "BAD_CURSOR" {
			return "cursor-binding"
		}
		t.cursors[k]--
		if t.cursors[k] == 0 {
			delete(t.cursors, k)
		}
		return ""
	case "range":
		if len(q.Path) < 2 {
			return "range"
		}
		parent := pathKey(q, q.Path[:len(q.Path)-1])
		if !allowed(t.ranges[parent], q.Path[len(q.Path)-1]) {
			return "range"
		}
		if v.OK {
			delete(t.ranges, parent)
			t.pending[k] = true
		} else if v.ExitCode() == 2 {
			t.samples[k] = true
		} else {
			return "range"
		}
		return ""
	}
	d, ok := v.Data.(wire.ExpandData)
	if !ok || q.Cmd != "expand" {
		return "prefix"
	}
	n := d.Node
	if len(q.Path) == 0 && (n.Slot.Name != "kind" || n.Slot.Kind != "enum") {
		return "root"
	}
	if q.Cursor == nil {
		if !t.pending[k] {
			return "unbound-prefix"
		}
		delete(t.pending, k)
	}
	if n.Completeness == "ranged" {
		if q.Cursor != nil || !rangeTotal(n) {
			return "range-total"
		}
		for _, o := range n.Options {
			if len(o.Path) != len(q.Path)+1 || !same(q.Path, o.Path[:len(q.Path)]) || !slices.Equal(o.Path[len(q.Path)].IDs, []string{o.ID}) {
				return "subset-hints"
			}
		}
		t.ranges[k] = n
		return ""
	}
	if len(n.Options) == 0 {
		return "empty-node"
	}
	if n.Completeness == "paged" {
		pg := t.page[k]
		if q.Cursor == nil {
			pg = &pages{slot: n.Slot, total: n.Total, ids: map[string]bool{}}
			t.page[k] = pg
		}
		if pg == nil || !same(pg.next, q.Cursor) || !same(pg.total, n.Total) || !same(pg.slot, n.Slot) {
			return "page-binding"
		}
		for _, o := range n.Options {
			if pg.ids[o.ID] || o.ID <= pg.last {
				return "page-order"
			}
			pg.ids[o.ID] = true
			pg.last = o.ID
		}
		pg.next = n.Cursor
		if n.Cursor == nil {
			if n.Total != nil && int64(len(pg.ids)) != *n.Total {
				return "page-total"
			}
			delete(t.page, k)
		}
		t.repeat[canon(q)] = canon(v)
		t.cursors[k]++
	} else if q.Cursor != nil {
		return "page-binding"
	}
	for _, o := range n.Options {
		if len(o.Path) <= len(q.Path) || !same(q.Path, o.Path[:len(q.Path)]) || o.Path[len(q.Path)].Name != n.Slot.Name {
			return "replacement-path"
		}
		if len(o.Path) > len(q.Path)+1 && (len(q.Path) > 0 || !o.Leaf || n.Completeness != "exact") {
			return "flatten"
		}
		child := pathKey(q, o.Path)
		if t.pending[child] || t.leaves[child] || t.legal[child] {
			return "duplicate-path"
		}
		if o.Leaf {
			t.leaves[child] = true
		} else {
			t.pending[child] = true
		}
	}
	return ""
}
func rangeTotal(n wire.ActionNode) bool {
	s := n.Slot
	if s.Kind == "int" {
		return n.Total == nil || *n.Total == (*s.Max-*s.Min) / *s.Step + 1
	}
	if *s.Max > int64(len(n.Options)) {
		return false
	}
	if n.Total == nil {
		return true
	}
	// Subsets count combinations, never materialize their product.
	total := new(big.Int)
	for i := *s.Min; i <= *s.Max; i++ {
		total.Add(total, new(big.Int).Binomial(int64(len(n.Options)), i))
		if total.BitLen() > 53 {
			return false
		}
	}
	return total.Int64() == *n.Total
}
func allowed(n wire.ActionNode, x wire.Step) bool {
	s := n.Slot
	if x.Name != s.Name {
		return false
	}
	if s.Kind == "int" {
		return x.Number != nil && *x.Number >= *s.Min && *x.Number <= *s.Max && (*x.Number-*s.Min)%*s.Step == 0
	}
	if s.Kind != "subset" || x.IDs == nil || int64(len(x.IDs)) < *s.Min || int64(len(x.IDs)) > *s.Max {
		return false
	}
	i := 0
	for _, o := range n.Options {
		if i < len(x.IDs) && o.ID == x.IDs[i] {
			i++
		}
	}
	return i == len(x.IDs)
}
