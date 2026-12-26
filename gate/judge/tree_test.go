package judge

import (
	"testing"

	"bge.invalid/engine/wire"
)

func TestRanges(t *testing.T) {
	lo, hi, step, total := int64(-5), int64(5), int64(3), int64(4)
	n := wire.ActionNode{Slot: wire.Slot{Kind: "int", Name: "bid", Min: &lo, Max: &hi, Step: &step}, Total: &total}
	if !rangeTotal(n) {
		t.Fatal("valid grid")
	}
	total++
	if rangeTotal(n) {
		t.Fatal("bad total")
	}
	for i := int64(-6); i <= 6; i++ {
		if allowed(n, wire.Step{Name: "bid", Number: &i}) != (i >= lo && i <= hi && (i-lo)%step == 0) {
			t.Fatal(i)
		}
	}
	lo, hi, total = 1, 2, 6
	n.Slot.Kind = "subset"
	n.Slot.Step = nil
	n.Options = []wire.Option{{ID: "z"}, {ID: "x"}, {ID: "y"}}
	if !rangeTotal(n) {
		t.Fatal("valid subset count")
	}
	total = 9
	if rangeTotal(n) {
		t.Fatal("product")
	}
	for _, tc := range []struct {
		ids []string
		ok  bool
	}{
		{[]string{"z", "x"}, true}, {[]string{"y"}, true}, {[]string{"x", "z"}, false}, {[]string{"x", "x"}, false}, {[]string{"y", "a"}, false}, {[]string{}, false}, {[]string{"z", "x", "y"}, false},
	} {
		if allowed(n, wire.Step{Name: "bid", IDs: tc.ids}) != tc.ok {
			t.Error(tc.ids)
		}
	}
}
func TestPageObligations(t *testing.T) {
	for _, tc := range []struct {
		id, why string
		total   int64
	}{
		{"b", "", 2}, {"a", "page-order", 2}, {"b", "page-total", 3},
	} {
		tr := newTree()
		tr.offer("A", "p1@1")
		q := wire.Request{V: 1, Cmd: "expand", Seat: "A", Match: "g", Basis: "p1@1"}
		token := "next"
		reply := func(id string, c *string) wire.Response {
			return wire.Response{V: 1, OK: true, Data: wire.ExpandData{Node: wire.ActionNode{
				Slot: wire.Slot{Name: "kind", Kind: "enum", RuleRef: wire.Refs{"TESTGAME:rules#1"}}, Cursor: c, Total: &tc.total, Completeness: "paged",
				Options: []wire.Option{{ID: id, Leaf: true, Path: wire.Path{{Name: "kind", IDs: []string{id}}}}},
			}}}
		}
		if why := tr.check("expand", q, reply("a", &token)); why != "" {
			t.Fatal(why)
		}
		if tr.check("repeat", q, reply("x", &token)) != "cursor-stability" {
			t.Fatal("drift")
		}
		q.Cursor = &token
		if why := tr.check("expand", q, reply(tc.id, nil)); why != tc.why {
			t.Fatal(tc.id, why)
		}
		if tr.complete() {
			t.Fatal("omitted leaf probes")
		}
	}
}
