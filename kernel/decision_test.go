package kernel_test

import (
	"reflect"
	"slices"
	"testing"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

func TestJoins(t *testing.T) {
	members := []string{"B", "A", "C"}
	w, err := kernel.OpenWindow("ordered", members)
	if err != nil || !slices.Equal(w.Eligible(), members[:1]) {
		t.Fatal("head")
	}
	if _, err = w.Answer("C", false); err == nil {
		t.Fatal("out of turn")
	}
	if next, err := w.Answer("B", false); err != nil || len(next.Eligible()) != 0 || next.Winner != "B" {
		t.Fatal("ordered did not close")
	}

	w, _ = kernel.OpenWindow("any", members)
	one, err := w.Answer("A", true)
	if err != nil || !slices.Equal(one.Eligible(), []string{"B", "C"}) || !slices.Equal(one.Passed, []string{"A"}) {
		t.Fatal("pass removed wrong members")
	}
	won, err := one.Answer("C", false)
	if err != nil || won.Winner != "C" || len(won.Eligible()) != 0 {
		t.Fatal("winner")
	}
	if _, err = won.Answer("B", false); err == nil {
		t.Fatal("second winner")
	}
	two, _ := one.Answer("B", true)
	three, err := two.Answer("C", true)
	if err != nil || len(three.Eligible()) != 0 || three.Winner != "" || !slices.Equal(three.Passed, []string{"A", "B", "C"}) {
		t.Fatal("all passes")
	}

	w, _ = kernel.OpenWindow("all", members)
	for _, s := range []string{"C", "B", "A"} {
		w, err = w.Answer(s, false)
		if err != nil || slices.Contains(w.Eligible(), s) {
			t.Fatal("seal")
		}
		if _, err = w.Answer(s, false); err == nil {
			t.Fatal("double seal")
		}
	}
	if len(w.Eligible()) != 0 || !slices.Equal(w.Sealed, members) {
		t.Fatal("resolution order")
	}
	empty, err := kernel.OpenWindow("all", nil)
	if err != nil || len(empty.Eligible()) != 0 {
		t.Fatal("empty group did not close")
	}
	if _, err = kernel.OpenWindow("wrong", members); err == nil {
		t.Fatal("bad join")
	}
	if _, err = kernel.OpenWindow("all", []string{"B", "B"}); err == nil {
		t.Fatal("duplicate members")
	}
}

func TestSeatIssuance(t *testing.T) {
	d := kernel.Decision{Key: "one", Context: "initial", Join: "all", Tags: []string{"strategic"}, RuleRef: wire.Refs{"S:rules#1"}}
	refresh := func(b kernel.Issuer, token string, fresh bool, items ...kernel.Decision) kernel.Issuer {
		t.Helper()
		next, err := b.Refresh(items, token, fresh)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	check := func(b kernel.Issuer, token, code string) {
		t.Helper()
		if _, got := b.Lookup(token); got != code {
			t.Fatalf("token %s got %q, expected %q", token, got, code)
		}
	}
	a := refresh(kernel.Issuer{Seat: "A"}, "", false, d)
	b := refresh(kernel.Issuer{Seat: "B", Ordinal: 1}, "", false, d)
	check(a, "p1@1", "")
	check(b, "p1@1", "NOT_YOURS")
	check(a, "p1@01", "USAGE")
	edit := refresh(a, "p1@1", false, d)
	check(edit, "p1@1", "STALE_BASIS")
	check(edit, "p1@2", "")
	check(edit, "p1@3", "NOT_YOURS")
	check(a, "p1@1", "")
	if !reflect.DeepEqual(b, refresh(b, "p1@1", false, d)) {
		t.Fatal("foreign edit affected prompt")
	}
	d.Context = "cost changed"
	changed := refresh(edit, "", false, d)
	check(changed, "p1@3", "")
	check(changed, "p1@2", "STALE_BASIS")
	suspended := refresh(changed, "", false)
	check(suspended, "p1@3", "STALE_BASIS")
	resumed := refresh(suspended, "", false, d)
	check(resumed, "p2@1", "")
	undo := refresh(resumed, "", true, d)
	check(undo, "p1@1", "STALE_BASIS")
	check(undo, "p2@1", "STALE_BASIS")
	check(undo, "p3@1", "")
	for _, tags := range [][]string{nil, {"strategic", "forced"}, {"forced", "forced"}, {"other"}} {
		d.Tags = tags
		if _, err := a.Refresh([]kernel.Decision{d}, "", false); err == nil {
			t.Fatal("invalid tags")
		}
	}
}
