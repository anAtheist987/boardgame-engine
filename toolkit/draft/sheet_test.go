package draft_test

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/draft"
)

func TestPublicInvalidation(t *testing.T) {
	s, _ := draft.New("A", "plan@1")
	s = apply(t, s, "A", bid("x", 4))
	s = apply(t, s, "A", op("seal", ""))
	if _, err := s.Reopen("B"); err == nil {
		t.Fatal("foreign reopen")
	}
	opened, err := s.Reopen("A")
	v, _ := opened.Observe("A")
	if err != nil || v.Sealed || v.Basis != "plan@3" || len(v.Items) != 1 || v.Items[0].ID != "x" {
		t.Fatal("reopen")
	}
	_, r, _ := opened.Apply("A", "plan@2", op("remove", "x"), rules(), commit)
	if r == nil || r.Code != "STALE_BASIS" {
		t.Fatal("old edit merged")
	}
	changed := rules()
	changed.Joint = func(rows []draft.Item) *wire.Reject {
		if *rows[0].Slots[0].Number > 3 {
			return &wire.Reject{Code: "OVER_BUDGET", RuleRef: changed.RuleRef}
		}
		return nil
	}
	out, r, e := opened.Apply("A", v.Basis, op("seal", ""), changed, commit)
	if e != nil || r == nil || r.Code != "OVER_BUDGET" || !reflect.DeepEqual(out, opened) {
		t.Fatal("context not revalidated")
	}
	published, e := s.Reveal(commit, rules().RuleRef, "bid", []string{"B"})
	if e != nil {
		t.Fatal(e)
	}
	if out, e := published.Reopen("A"); e == nil || len(out.ObservePart("B", "bid")) != 1 {
		t.Fatal("retracted publication")
	}
}

func ExampleSheet_Apply() {
	sheet, _ := draft.New("A", "p1@1")
	rules := draft.Rules{
		RuleRef: wire.Refs{"DEMO:rules#1"},
		Entry: func(id string, slots wire.Path) (string, *wire.Reject) {
			if len(slots) != 1 || slots[0].Name != "amount" || slots[0].Number == nil || *slots[0].Number < 0 {
				return "", &wire.Reject{Code: "INVALID_AMOUNT", RuleRef: wire.Refs{"DEMO:rules#1"}}
			}
			return "bid", nil
		},
		Joint: func(rows []draft.Item) *wire.Reject {
			if len(rows) != 1 {
				return &wire.Reject{Code: "ONE_BID", RuleRef: wire.Refs{"DEMO:rules#1"}}
			}
			return nil
		},
	}
	amount := int64(2)
	add := wire.Action{Kind: "draft.add", Path: wire.Path{
		{Name: "kind", IDs: []string{"draft.add"}},
		{Name: "itemId", IDs: []string{"i1"}},
		{Name: "amount", Number: &amount},
	}}
	sheet, reject, err := sheet.Apply("A", "p1@1", add, rules, nil)
	view, _ := sheet.Observe("A")
	fmt.Println(view.Basis, reject, err)
	record := func(stop wire.Stop) error { fmt.Println(stop.Reason); return nil }
	seal := wire.Action{Kind: "draft.seal", Path: wire.Path{{Name: "kind", IDs: []string{"draft.seal"}}}}
	sealed, reject, err := sheet.Apply("A", view.Basis, seal, rules, record)
	fmt.Println(len(sealed.ObservePart("B", "bid")), reject, err)
	shown, err := sealed.Reveal(record, rules.RuleRef, "bid", []string{"B"})
	fmt.Println(*shown.ObservePart("B", "bid")[0][0].Number, err)
	// Output:
	// p1@2 <nil> <nil>
	// other-seat
	// 0 <nil> <nil>
	// hidden
	// 2 <nil>
}

func rules() draft.Rules {
	refs := wire.Refs{"DEMO:rules#1"}
	return draft.Rules{
		RuleRef: refs,
		Entry: func(id string, slots wire.Path) (string, *wire.Reject) {
			if len(slots) == 1 {
				s := slots[0]
				if s.Name == "order" && len(s.IDs) == 1 {
					return "orders", nil
				}
				if s.Name == "bid" && s.Number != nil && *s.Number >= 0 {
					return "bid", nil
				}
			}
			return "", &wire.Reject{Code: "BAD_ITEM", RuleRef: refs}
		},
		Joint: func(rows []draft.Item) *wire.Reject {
			sum := int64(0)
			used := map[string]bool{}
			for _, row := range rows {
				s := row.Slots[0]
				if row.Part == "bid" {
					sum += *s.Number
					continue
				}
				if used[s.IDs[0]] {
					return &wire.Reject{Code: "CONFLICT", RuleRef: refs}
				}
				used[s.IDs[0]] = true
			}
			if sum > 5 {
				return &wire.Reject{Code: "OVER_BUDGET", RuleRef: refs}
			}
			return nil
		},
	}
}

func op(kind, id string, slots ...wire.Step) wire.Action {
	kind = "draft." + kind
	p := wire.Path{{Name: "kind", IDs: []string{kind}}}
	if id != "" {
		p = append(p, wire.Step{Name: "itemId", IDs: []string{id}})
	}
	return wire.Action{Kind: kind, Path: append(p, slots...)}
}
func bid(id string, n int64) wire.Action { return op("add", id, wire.Step{Name: "bid", Number: &n}) }
func order(id, dest string) wire.Action {
	return op("add", id, wire.Step{Name: "order", IDs: []string{dest}})
}
func commit(wire.Stop) error { return nil }
func apply(t *testing.T, s draft.Sheet, seat string, a wire.Action) draft.Sheet {
	t.Helper()
	v, ok := s.Observe(seat)
	if !ok {
		t.Fatal("owner missing")
	}
	out, r, e := s.Apply(seat, v.Basis, a, rules(), func(stop wire.Stop) error {
		if a.Kind != "draft.seal" || stop.Reason != "other-seat" {
			t.Fatal("unexpected stop")
		}
		return nil
	})
	if e != nil || r != nil {
		t.Fatal("operation failed", r, e)
	}
	return out
}

func TestJointFailureAndFreshness(t *testing.T) {
	s, e := draft.New("A", "p@1")
	if e != nil {
		t.Fatal(e)
	}
	s = apply(t, s, "A", bid("one", 3))
	s = apply(t, s, "A", bid("two", 3))
	before, _ := s.Observe("A")
	if before.Basis != "p@3" || len(before.Items) != 2 {
		t.Fatal("private version")
	}
	check := func(a wire.Action, code string) {
		t.Helper()
		next, r, err := s.Apply("A", before.Basis, a, rules(), func(wire.Stop) error { t.Fatal("crossed before validation"); return nil })
		if err != nil || r == nil || r.Code != code || len(r.RuleRef) == 0 || !reflect.DeepEqual(next, s) {
			t.Fatal("reject", code, r, err)
		}
		if now, _ := next.Observe("A"); !reflect.DeepEqual(now, before) {
			t.Fatal("rejection changed draft")
		}
	}
	check(op("seal", ""), "OVER_BUDGET")
	check(bid("two", 0), "ILLEGAL_DRAFT")
	check(op("remove", "unknown"), "ILLEGAL_DRAFT")
	check(bid("three", -1), "BAD_ITEM")
	s = apply(t, s, "A", op("remove", "one"))
	before, _ = s.Observe("A")
	if before.Basis != "p@4" || len(before.Items) != 1 || before.Items[0].ID != "two" {
		t.Fatal("remove")
	}
	check(bid("one", 1), "ILLEGAL_DRAFT")
	s = apply(t, s, "A", order("a", "X"))
	s = apply(t, s, "A", order("b", "X"))
	before, _ = s.Observe("A")
	check(op("seal", ""), "CONFLICT")
	s = apply(t, s, "A", op("remove", "a"))
	s = apply(t, s, "A", op("seal", ""))
	v, _ := s.Observe("A")
	if !v.Sealed || len(v.Items) != 2 || v.Items[1].ID != "b" {
		t.Fatal("freeze")
	}
	for _, a := range []wire.Action{op("remove", "two"), op("seal", ""), bid("new", 1)} {
		out, r, e := s.Apply("A", v.Basis, a, rules(), commit)
		if r == nil || r.Code != "STALE_BASIS" || e != nil || !reflect.DeepEqual(s, out) {
			t.Fatal("edited sealed sheet")
		}
	}
}

func TestStopBeforeReadiness(t *testing.T) {
	halt := errors.New("preview")
	s, _ := draft.New("A", "p@1")
	for _, sheet := range []draft.Sheet{s, apply(t, s, "A", bid("x", 2))} {
		v, _ := sheet.Observe("A")
		calls := 0
		preview := func(stop wire.Stop) error {
			calls++
			if stop.Reason != "other-seat" || !reflect.DeepEqual(stop.RuleRef, rules().RuleRef) {
				t.Fatal("wrong seal stop")
			}
			return halt
		}
		out, r, e := sheet.Apply("A", v.Basis, op("seal", ""), rules(), preview)
		if r != nil || e != halt || calls != 1 || !reflect.DeepEqual(out, sheet) {
			t.Fatal("seal leaked readiness")
		}
		if _, _, e := sheet.Apply("A", v.Basis, op("seal", ""), rules(), nil); e == nil {
			t.Fatal("missing stop")
		}
		sealed := apply(t, sheet, "A", op("seal", ""))
		for _, source := range []draft.Sheet{sheet, sealed} {
			out, e := source.Reveal(func(stop wire.Stop) error {
				if stop.Reason != "hidden" {
					t.Fatal("wrong reveal stop")
				}
				return halt
			}, rules().RuleRef, "bid", []string{"B"})
			if e != halt || !reflect.DeepEqual(out, source) {
				t.Fatal("reveal tested hidden contents")
			}
		}
	}
}

func TestPartitionsAndCopies(t *testing.T) {
	s, _ := draft.New("A", "p@1")
	a := order("canary", "secret1")
	s = apply(t, s, "A", a)
	a.Path[2].IDs[0] = "changed"
	s = apply(t, s, "A", bid("privateID", 4))
	s = apply(t, s, "A", order("last", "secret2"))
	v, _ := s.Observe("A")
	v.Items[0].Slots[0].IDs[0] = "changed"
	*v.Items[1].Slots[0].Number = 0
	if _, e := s.Reveal(commit, rules().RuleRef, "bid", []string{"B"}); e == nil {
		t.Fatal("early reveal")
	}
	sealed := apply(t, s, "A", op("seal", ""))
	out, e := sealed.Reveal(commit, rules().RuleRef, "bid", []string{"B", "C"})
	if e != nil {
		t.Fatal(e)
	}
	for _, seat := range []string{"B", "C"} {
		if v, ok := out.Observe(seat); ok || !reflect.DeepEqual(v, draft.View{}) {
			t.Fatal("foreign view")
		}
		if len(out.ObservePart(seat, "orders")) != 0 || len(sealed.ObservePart(seat, "bid")) != 0 {
			t.Fatal("order leak")
		}
		got := out.ObservePart(seat, "bid")
		data, err := wire.Canonical(got)
		if err != nil || string(data) != `[[{"name":"bid","number":4}]]` {
			t.Fatal("bid leaked metadata or value changed")
		}
		*got[0][0].Number = 7
	}
	if len(out.ObservePart("D", "bid")) != 0 {
		t.Fatal("wrong recipient")
	}
	public, e := out.Reveal(commit, rules().RuleRef, "orders", []string{"B"})
	if e != nil {
		t.Fatal(e)
	}
	got := public.ObservePart("B", "orders")
	if len(got) != 2 || got[0][0].IDs[0] != "secret1" || got[1][0].IDs[0] != "secret2" || len(public.ObservePart("C", "orders")) != 0 {
		t.Fatal("order release")
	}
}

func TestInvalidInputsAndIsolation(t *testing.T) {
	s, _ := draft.New("A", "p@1")
	s = apply(t, s, "A", order("x", "a"))
	bad := bid("y", 1)
	bad.Path[0].IDs[0] = "draft.remove"
	for _, a := range []wire.Action{{}, bad, op("add", ""), op("seal", "x"), op("remove", "x", wire.Step{Name: "extra"}), op("unknown", "x"),
		op("add", "x!"), op("add", "y", wire.Step{Name: "order", IDs: []string{"a", "a"}})} {
		next, r, e := s.Apply("A", "p@2", a, rules(), commit)
		if r == nil || e != nil || !reflect.DeepEqual(next, s) {
			t.Fatal("bad draft action")
		}
	}
	for _, tc := range []struct{ seat, basis, code string }{{"A", "p@1", "STALE_BASIS"}, {"B", "p@2", "NOT_YOURS"}, {"A", "other@2", "NOT_YOURS"}} {
		_, r, e := s.Apply(tc.seat, tc.basis, op("remove", "x"), rules(), commit)
		if r == nil || r.Code != tc.code || e != nil {
			t.Fatal("bad binding")
		}
	}
	r := rules()
	veto := &wire.Reject{Code: "LOCKED", RuleRef: r.RuleRef}
	r.Remove = func(row draft.Item) *wire.Reject { row.Slots[0].IDs[0] = "changed"; return veto }
	r.Joint = func(rows []draft.Item) *wire.Reject { rows[0].Slots[0].IDs[0] = "changed"; return veto }
	for _, a := range []wire.Action{op("remove", "x"), op("seal", "")} {
		_, reject, e := s.Apply("A", "p@2", a, r, commit)
		v, _ := s.Observe("A")
		if reject != veto || e != nil || v.Items[0].Slots[0].IDs[0] != "a" {
			t.Fatal("validator escaped isolation")
		}
	}
}

func TestSevenIndependentSheets(t *testing.T) {
	seats := strings.Split("ABCDEFG", "")
	run := func(ordering string) string {
		sheets := map[string]draft.Sheet{}
		for _, seat := range seats {
			s, e := draft.New(seat, "plan@1")
			if e != nil {
				t.Fatal(e)
			}
			sheets[seat] = s
		}
		for _, seat := range seats {
			s := sheets[seat]
			if v, _ := s.Observe(seat); v.Basis != "plan@1" {
				t.Fatal("foreign version change")
			}
			s = apply(t, s, seat, order("x", "private."+seat))
			s = apply(t, s, seat, bid("y", int64(seat[0]-'A')%5))
			sheets[seat] = s
		}
		for _, seat := range strings.Split(ordering, "") {
			sheets[seat] = apply(t, sheets[seat], seat, op("seal", ""))
			for _, other := range seats {
				if other != seat && len(sheets[seat].ObservePart(other, "bid")) != 0 {
					t.Fatal("early release")
				}
			}
		}
		var bids [][]wire.Path
		for _, seat := range seats {
			s, e := sheets[seat].Reveal(commit, rules().RuleRef, "bid", seats)
			if e != nil {
				t.Fatal(e)
			}
			bids = append(bids, s.ObservePart("A", "bid"))
			if seat != "A" && len(s.ObservePart("A", "orders")) != 0 {
				t.Fatal("sibling disclosure")
			}
		}
		hash, e := wire.Digest(bids)
		if e != nil {
			t.Fatal(e)
		}
		return hash
	}
	if run("ABCDEFG") != run("GEBADFC") {
		t.Fatal("seal order affected settlement")
	}
}
