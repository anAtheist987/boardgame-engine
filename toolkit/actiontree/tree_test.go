package actiontree_test

import (
	"fmt"
	"reflect"
	"testing"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/actiontree"
)

func TestRangeLimitsAndWireRoundTrip(t *testing.T) {
	bounds := slot("amount", "int")
	bounds.Min, bounds.Max, bounds.Step = num(-wire.MaxInt), num(wire.MaxInt), num(1)
	tree := actiontree.Tree{Seat: "A", Basis: "p@2", Next: func(p wire.Path) (*actiontree.Branch, *wire.Reject) {
		switch len(p) {
		case 0:
			return kinds(), nil
		case 1:
			return &actiontree.Branch{Slot: bounds}, nil
		default:
			return nil, nil
		}
	}}
	path := wire.Path{ids("kind", "go")}
	n, r := tree.Expand("A", "p@2", path, nil)
	if r != nil || n.Total != nil || n.Completeness != "ranged" {
		t.Fatal("oversized integer count")
	}
	for _, v := range []int64{-wire.MaxInt, 0, wire.MaxInt} {
		a := wire.Action{Kind: "go", Path: append(path, wire.Step{Name: "amount", Number: num(v)})}
		if r := tree.Validate("A", "p@2", a); r != nil {
			t.Fatal(r)
		}
	}
	calls := 0
	paged, r := places(65, &calls).Expand("A", "p@2", path, nil)
	if r != nil {
		t.Fatal(r)
	}
	flat, r := places(2, &calls).Expand("A", "p@2", nil, nil)
	if r != nil {
		t.Fatal(r)
	}
	for _, node := range []wire.ActionNode{n, paged, flat} {
		response := wire.Response{V: 1, OK: true, Data: wire.ExpandData{Node: node}}
		packet, e := wire.Canonical(response)
		if e != nil {
			t.Fatal(e)
		}
		decoded, e := wire.DecodeResponse(packet)
		if e != nil || !reflect.DeepEqual(decoded.Data, response.Data) {
			t.Fatal("expand codec mismatch", e)
		}
	}
	*n.Slot.Min = 0
	n.Slot.RuleRef[0] = "changed"
	if *bounds.Min != -wire.MaxInt || bounds.RuleRef[0] != "DEMO:rules#1" {
		t.Fatal("aliased slot")
	}
}

func TestProviderFaults(t *testing.T) {
	for _, branch := range []*actiontree.Branch{
		nil,
		{Slot: slot("place", "space")},
		{Slot: slot("kind", "enum")},
		{Slot: slot("kind", "enum"), Choices: []actiontree.Choice{{ID: "x"}, {ID: "x"}}},
		{Slot: slot("kind", "enum"), Count: 2, At: func(i int) actiontree.Choice { return actiontree.Choice{ID: "x"} }},
		{Slot: slot("kind", "enum"), Count: 1, At: func(i int) actiontree.Choice { return actiontree.Choice{ID: "!"} }},
	} {
		tree := actiontree.Tree{Seat: "A", Basis: "p@1", Next: func(p wire.Path) (*actiontree.Branch, *wire.Reject) {
			if len(p) > 0 {
				return nil, nil
			}
			return branch, nil
		}}
		_, r := tree.Expand("A", "p@1", nil, nil)
		requireCode(t, r, "PROVIDER_FAULT")
	}
	tree := actiontree.Tree{Seat: "A", Basis: "p@1", Next: func(p wire.Path) (*actiontree.Branch, *wire.Reject) {
		if len(p) == 0 {
			return kinds(), nil
		}
		return nil, &wire.Reject{Code: "UNREACHABLE", RuleRef: wire.Refs{"DEMO:rules#1"}}
	}}
	_, r := tree.Expand("A", "p@1", nil, nil)
	requireCode(t, r, "PROVIDER_FAULT")
}

func ExampleTree_Expand() {
	tree := actiontree.Tree{Seat: "A", Basis: "p1@1", Next: func(p wire.Path) (*actiontree.Branch, *wire.Reject) {
		if len(p) > 0 {
			return nil, nil
		}
		return &actiontree.Branch{
			Slot:    wire.Slot{Name: "kind", Kind: "enum", RuleRef: wire.Refs{"DEMO:rules#1"}},
			Choices: []actiontree.Choice{{ID: "finish", Label: "Finish"}},
		}, nil
	}}
	node, reject := tree.Expand("A", "p1@1", nil, nil)
	fmt.Println(reject, node.Completeness, node.Options[0].Label)
	a := wire.Action{Kind: "finish", Path: node.Options[0].Path}
	fmt.Println(tree.Validate("A", "p1@1", a))
	// Output:
	// <nil> exact Finish
	// <nil>
}

func slot(name, kind string) wire.Slot {
	return wire.Slot{Name: name, Kind: kind, RuleRef: wire.Refs{"DEMO:rules#1"}}
}
func ids(name string, v ...string) wire.Step { return wire.Step{Name: name, IDs: v} }
func num(n int64) *int64                     { return &n }
func indexed(n int, calls *int) *actiontree.Branch {
	return &actiontree.Branch{Slot: slot("place", "space"), Count: n, At: func(i int) actiontree.Choice {
		*calls++
		return actiontree.Choice{ID: fmt.Sprintf("s%09d", i), Label: "Place"}
	}}
}
func kinds() *actiontree.Branch {
	return &actiontree.Branch{Slot: slot("kind", "enum"), Choices: []actiontree.Choice{{ID: "move"}, {ID: "go"}}}
}
func places(n int, calls *int) actiontree.Tree {
	return actiontree.Tree{Seat: "A", Basis: "p@2", Order: "v1", Next: func(p wire.Path) (*actiontree.Branch, *wire.Reject) {
		switch len(p) {
		case 0:
			return kinds(), nil
		case 1:
			return indexed(n, calls), nil
		default:
			return nil, nil
		}
	}}
}
func requireCode(t *testing.T, r *wire.Reject, code string) {
	t.Helper()
	if r == nil || r.Code != code || len(r.RuleRef) == 0 {
		t.Fatalf("expected %s, got %v", code, r)
	}
}

func TestFlattenAndValidate(t *testing.T) {
	calls := 0
	tree := places(16, &calls)
	root, r := tree.Expand("A", "p@2", nil, nil)
	if r != nil || root.Completeness != "exact" || root.Cursor != nil || len(root.Options) != 32 || *root.Total != 32 || calls != 32 {
		t.Fatal("flatten", r, calls)
	}
	seen := map[string]bool{}
	for _, opt := range root.Options {
		if !opt.Leaf || len(opt.Path) != 2 || seen[opt.ID] || !wire.ValidID(opt.ID) {
			t.Fatal("leaf or ID")
		}
		seen[opt.ID] = true
		if r := tree.Validate("A", "p@2", wire.Action{Kind: opt.Path[0].IDs[0], Path: opt.Path}); r != nil {
			t.Fatal(r)
		}
		_, r := tree.Expand("A", "p@2", opt.Path, nil)
		requireCode(t, r, "ILLEGAL_PATH")
		if *r.Slot != "place" || r.RuleRef[0] != "DEMO:rules#1" {
			t.Fatal("missing citation")
		}
	}
	root.Options[0].Path[0].IDs[0] = "changed"
	if root.Options[1].Path[0].IDs[0] != "go" {
		t.Fatal("aliased paths")
	}
	for _, a := range []wire.Action{
		{}, {Kind: "move", Path: root.Options[1].Path}, {Kind: "go", Path: wire.Path{ids("kind", "go")}},
		{Kind: "go", Path: append(root.Options[1].Path, ids("extra", "bad"))},
		{Kind: "go", Path: wire.Path{ids("kind", "go"), ids("bad", "s000000000")}},
		{Kind: "go", Path: wire.Path{ids("kind", "go"), ids("place", "s000000099")}},
	} {
		requireCode(t, tree.Validate("A", "p@2", a), "ILLEGAL_PATH")
	}
}

func TestBoundedProduct(t *testing.T) {
	calls := 0
	tree := places(17, &calls)
	tree.Next = func(p wire.Path) (*actiontree.Branch, *wire.Reject) {
		if len(p) == 0 {
			return kinds(), nil
		}
		if len(p) == 1 && p[0].IDs[0] == "go" {
			return indexed(16, &calls), nil
		}
		if len(p) == 1 {
			return indexed(17, &calls), nil
		}
		return nil, nil
	}
	node, r := tree.Expand("A", "p@2", nil, nil)
	if r != nil || len(node.Options) != 2 || node.Options[0].Leaf || calls > 32 {
		t.Fatal("33 leaves", r, calls)
	}
	calls = 0
	tree.Next = func(p wire.Path) (*actiontree.Branch, *wire.Reject) {
		if len(p) == 0 {
			return kinds(), nil
		}
		if len(p) == 8 {
			return nil, nil
		}
		return indexed(100000000, &calls), nil
	}
	node, r = tree.Expand("A", "p@2", nil, nil)
	if r != nil || len(node.Options) != 2 || calls != 0 {
		t.Fatal("eager product", calls)
	}
	node, r = tree.Expand("A", "p@2", node.Options[0].Path, nil)
	if r != nil || node.Completeness != "paged" || *node.Total != 100000000 || calls != 32 || node.Options[0].Leaf {
		t.Fatal("unbounded page", calls)
	}
}

func TestCursorAndPages(t *testing.T) {
	calls := 0
	tree := places(65, &calls)
	prefix := wire.Path{ids("kind", "move")}
	var cursor, first *string
	count := 0
	for {
		node, r := tree.Expand("A", "p@2", prefix, cursor)
		if r != nil || len(node.Options) > 32 || len(node.Options) == 0 || node.Completeness != "paged" || *node.Total != 65 {
			t.Fatal("page", r)
		}
		again, r := tree.Expand("A", "p@2", prefix, cursor)
		if r != nil || !reflect.DeepEqual(node, again) {
			t.Fatal("unstable page")
		}
		for _, o := range node.Options {
			if o.ID != fmt.Sprintf("s%09d", count) || len(o.Path) != 2 || !o.Leaf || o.Path[0].IDs[0] != "move" || o.Path[1].IDs[0] != o.ID {
				t.Fatal("page order or path")
			}
			count++
		}
		cursor = node.Cursor
		if cursor == nil {
			break
		}
		if first == nil {
			first = cursor
		}
		if count >= 65 {
			t.Fatal("cursor past end")
		}
	}
	if count != 65 || first == nil {
		t.Fatal("missing page")
	}
	for _, bad := range []string{"", "1", "-32", "32", "64" + (*first)[2:], *first + "a"} {
		_, r := tree.Expand("A", "p@2", prefix, &bad)
		requireCode(t, r, "BAD_CURSOR")
		_, r = tree.Expand("A", "p@1", prefix, &bad)
		requireCode(t, r, "STALE_BASIS")
	}
	_, r := tree.Expand("B", "p@2", prefix, first)
	requireCode(t, r, "NOT_YOURS")
	_, r = tree.Expand("A", "p@2", wire.Path{ids("kind", "go")}, first)
	requireCode(t, r, "BAD_CURSOR")
	for i := 0; i < 4; i++ {
		changed := tree
		switch i {
		case 0:
			changed.Seat = "B"
		case 1:
			changed.Basis = "p@3"
		case 2:
			changed.Order = "v2"
		case 3:
			changed = places(32, &calls)
		}
		_, r := changed.Expand(changed.Seat, changed.Basis, prefix, first)
		requireCode(t, r, "BAD_CURSOR")
	}
}

func TestRanges(t *testing.T) {
	tree := actiontree.Tree{Seat: "A", Basis: "p@2", Next: func(p wire.Path) (*actiontree.Branch, *wire.Reject) {
		switch len(p) {
		case 0:
			return kinds(), nil
		case 1:
			s := slot("amount", "int")
			s.Min, s.Max, s.Step = num(-3), num(4), num(2)
			return &actiontree.Branch{Slot: s}, nil
		case 2:
			s := slot("team", "subset")
			s.Min, s.Max = num(0), num(2)
			return &actiontree.Branch{Slot: s, Choices: []actiontree.Choice{{ID: "z"}, {ID: "a"}, {ID: "c"}}}, nil
		default:
			if *p[1].Number < 0 && len(p[2].IDs) > 1 {
				return nil, &wire.Reject{Code: "CONFLICT", RuleRef: wire.Refs{"DEMO:rules#2"}}
			}
			return nil, nil
		}
	}}
	p := wire.Path{ids("kind", "go")}
	n, r := tree.Expand("A", "p@2", p, nil)
	if r != nil || n.Completeness != "ranged" || n.Options == nil || len(n.Options) != 0 || *n.Total != 4 || n.Cursor != nil {
		t.Fatal("integer range")
	}
	p = append(p, wire.Step{Name: "amount", Number: num(3)})
	n, r = tree.Expand("A", "p@2", p, nil)
	if r != nil || n.Completeness != "ranged" || len(n.Options) != 3 || n.Cursor != nil {
		t.Fatal("subset")
	}
	for i, c := range []string{"z", "a", "c"} {
		o := n.Options[i]
		if o.Leaf || o.ID != c || len(o.Path) != 3 || !reflect.DeepEqual(o.Path[2], ids("team", c)) {
			t.Fatal("hint")
		}
	}
	validate := func(value int64, team []string) *wire.Reject {
		return tree.Validate("A", "p@2", wire.Action{Kind: "go", Path: wire.Path{p[0], {Name: "amount", Number: num(value)}, ids("team", team...)}})
	}
	for _, v := range []int64{-3, -1, 1, 3} {
		if r := validate(v, []string{}); r != nil {
			t.Fatal(r)
		}
	}
	if r := validate(3, []string{"z", "a"}); r != nil {
		t.Fatal(r)
	}
	for _, v := range []int64{-5, -2, 0, 4, 5} {
		requireCode(t, validate(v, []string{}), "ILLEGAL_PATH")
	}
	for _, team := range [][]string{nil, {"a", "z"}, {"a", "a"}, {"z", "a", "c"}, {"x"}} {
		requireCode(t, validate(3, team), "ILLEGAL_PATH")
	}
	requireCode(t, validate(-1, []string{"z", "c"}), "CONFLICT")
}
