package secret_test

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/secret"
)

func TestEmptyReleaseStillCrosses(t *testing.T) {
	var s secret.Store
	called := false
	record := func(stop wire.Stop) error {
		if stop.Reason != "hidden" || called {
			t.Fatal("wrong crossing")
		}
		called = true
		return nil
	}
	selectNone := func() []secret.Grant {
		if !called {
			t.Fatal("selected before crossing")
		}
		return nil
	}
	next, e := s.Reveal(record, wire.Refs{"DEMO:rules#1"}, selectNone)
	if e != nil || !called || !reflect.DeepEqual(s, next) {
		t.Fatal("empty release")
	}
	for _, refs := range []wire.Refs{nil, {"bad"}, {"DEMO:rules#1", "DEMO:rules#1"}} {
		if _, err := s.Reveal(record, refs, selectNone); err == nil {
			t.Fatal("invalid initiation")
		}
	}
}

func ExampleStore_Reveal() {
	var vault secret.Store
	bid := secret.Key{Owner: "A", ID: "bid"}
	orders := secret.Key{Owner: "A", ID: "orders"}
	vault, _ = vault.Put(bid, wire.Fields{"amount": int64(2)})
	vault, _ = vault.Put(orders, wire.Fields{"destination": "north"})
	record := func(stop wire.Stop) error { fmt.Println(stop.Reason); return nil }
	next, err := vault.Reveal(record, wire.Refs{"DEMO:rules#1"}, func() []secret.Grant {
		return []secret.Grant{{Key: bid, To: []string{"B", "C"}}}
	})
	fmt.Println(err, len(vault.Observe("B")), next.Observe("B")[0].Key.ID, len(next.Observe("C")))
	// Output:
	// hidden
	// <nil> 0 bid 1
}

func accept(wire.Stop) error { return nil }

func TestHiddenBeforeLookupAndSelection(t *testing.T) {
	refs := wire.Refs{"DEMO:rules#1"}
	halt := errors.New("preview")
	calls := 0
	preview := func(stop wire.Stop) error {
		if stop.Reason != "hidden" || !reflect.DeepEqual(stop.RuleRef, refs) {
			t.Fatal("wrong stop")
		}
		stop.RuleRef[0] = "changed"
		calls++
		return halt
	}
	key := secret.Key{Owner: "A", ID: "plan"}
	var empty secret.Store
	full, err := empty.Put(key, wire.Fields{"private": "canary"})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []secret.Store{empty, full} {
		if p, ok := s.Lookup("B", key); ok || !reflect.DeepEqual(p, secret.Part{}) {
			t.Fatal("existence leak")
		}
		if seen := s.Observe("B"); seen == nil || len(seen) != 0 || cap(seen) != 0 {
			t.Fatal("size leak")
		}
		if p, ok, e := s.Read(preview, refs, key); e != halt || ok || p.Fields != nil {
			t.Fatal("read before stop")
		}
		if _, e := s.Reveal(preview, refs, func() []secret.Grant { t.Fatal("selected before stop"); return nil }); e != halt {
			t.Fatal("missed reveal stop")
		}
		if _, _, e := s.Read(nil, refs, key); e == nil {
			t.Fatal("nil boundary")
		}
		if _, _, e := s.Read(accept, nil, key); e == nil {
			t.Fatal("missing ref")
		}
	}
	if calls != 4 || refs[0] != "DEMO:rules#1" {
		t.Fatal("boundary count or alias")
	}
	if _, ok, e := empty.Read(accept, refs, key); ok || e != nil {
		t.Fatal("absent")
	}
	if p, ok, e := full.Read(accept, refs, key); !ok || e != nil || p.Fields["private"] != "canary" {
		t.Fatal("settlement")
	}
}

func TestAudienceIsolationAndAtomicity(t *testing.T) {
	refs := wire.Refs{"DEMO:rules#1"}
	bid := secret.Key{Owner: "A", ID: "bid"}
	orders := secret.Key{Owner: "A", ID: "orders"}
	leader := secret.Key{Owner: "B", ID: "leader"}
	var s secret.Store
	fields := wire.Fields{"value": "canary"}
	for _, key := range []secret.Key{leader, orders, bid} {
		var err error
		s, err = s.Put(key, fields)
		if err != nil {
			t.Fatal(err)
		}
	}
	fields["value"] = "mutated"
	a := s.Observe("A")
	if len(a) != 2 || a[0].Key != bid || a[1].Key != orders || a[0].Fields["value"] != "canary" {
		t.Fatal("owner or ordering")
	}
	a[0].Fields["value"] = "mutated"
	grants := []secret.Grant{{Key: bid, To: []string{"B", "C", "C"}}, {Key: leader, To: []string{"C"}}}
	next, err := s.Reveal(accept, refs, func() []secret.Grant { return grants })
	if err != nil || len(next.Observe("B")) != 2 || len(next.Observe("C")) != 2 || len(s.Observe("C")) != 0 || len(next.Observe("D")) != 0 {
		t.Fatal("audiences")
	}
	if _, ok := next.Lookup("B", orders); ok {
		t.Fatal("bid released orders")
	}
	p, ok := next.Lookup("B", bid)
	if !ok || p.Fields["value"] != "canary" {
		t.Fatal("bid")
	}
	p.Fields["value"] = "mutated"
	if next.Observe("C")[0].Fields["value"] != "canary" {
		t.Fatal("aliased result")
	}
	replaced, err := next.Put(bid, wire.Fields{"value": int64(8)})
	if err != nil || len(replaced.Observe("C")) != 1 || len(next.Observe("C")) != 2 {
		t.Fatal("old audience inherited")
	}
	for _, bad := range []secret.Grant{{Key: secret.Key{}, To: []string{"D"}}, {Key: orders}, {Key: orders, To: []string{"D", "!"}}} {
		out, e := s.Reveal(accept, refs, func() []secret.Grant { return append(grants, bad) })
		if e == nil || !reflect.DeepEqual(out, s) || len(s.Observe("C")) != 0 {
			t.Fatal("partial reveal")
		}
	}
	if _, e := s.Put(bid, wire.Fields{"value": []string{"x"}}); e == nil {
		t.Fatal("mutable field")
	}
}
