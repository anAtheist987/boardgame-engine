package kernel_test

import (
	"reflect"
	"testing"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

func TestRNGVectors(t *testing.T) {
	// SHA-256 of a zero seed followed by the indicated 8-byte counter.
	var seed [32]byte
	for _, tc := range []struct {
		start       uint64
		bound, want int64
		raw         string
	}{
		{0, 6, 0, "3185397464471143308"},
		{1, 1, 0, "639513788490492620"},
		{2, wire.MaxInt, 6320860543854130, "10905031958780453240"},
		{^uint64(0) - 1, 4294967303, 2944425486, "10310738423104803763"},
	} {
		r := kernel.NewRNG(seed, tc.start)
		replay := r
		refs := wire.Refs{"S:rules#1", "S:rules#2"}
		v, attempts, err := r.Draw(tc.bound, refs)
		if err != nil || v != tc.want || r.Counter() != tc.start+1 || len(attempts) != 1 ||
			attempts[0].Raw != tc.raw || !attempts[0].Accepted || *attempts[0].Result != v ||
			attempts[0].Bound != tc.bound || !reflect.DeepEqual(attempts[0].RuleRef, refs) {
			t.Fatalf("bad sample at %d", tc.start)
		}
		if _, err := wire.Canonical(attempts); err != nil {
			t.Fatal(err)
		}
		again, trace, err := replay.Draw(tc.bound, refs)
		if again != v || !reflect.DeepEqual(trace, attempts) || err != nil {
			t.Fatal("replay diverged")
		}
		refs[0] = "S:rules#3"
		if attempts[0].RuleRef[0] != "S:rules#1" {
			t.Fatal("mutable trace")
		}
	}
	for i := range seed {
		seed[i] = byte(i)
	}
	r := kernel.NewRNG(seed, 0)
	v, trace, err := r.Draw(6, wire.Refs{"S:rules#1"})
	if err != nil || v != 1 || trace[0].Raw != "12238220826280364221" {
		t.Fatal("seed order")
	}
}

func TestRNGRejectionAndExhaustion(t *testing.T) {
	r := kernel.NewRNG([32]byte{}, 206)
	refs := wire.Refs{"S:rules#1"}
	result, trace, err := r.Draw(9005000231485439, refs)
	if err != nil || result != 8212437801778254 || len(trace) != 2 || r.Counter() != 208 ||
		trace[0].Counter != "206" || trace[0].Raw != "3468043071577964" || trace[0].Accepted || trace[0].Result != nil ||
		trace[1].Counter != "207" || trace[1].Raw != "1755182482709953420" || !trace[1].Accepted || *trace[1].Result != result {
		t.Fatal("wrong rejection sampling trace")
	}
	for _, tc := range []struct {
		n    int64
		refs wire.Refs
	}{{-1, refs}, {0, refs}, {wire.MaxInt + 1, refs}, {1, nil}, {1, wire.Refs{"bad"}}, {1, wire.Refs{refs[0], refs[0]}}} {
		if _, trace, err := r.Draw(tc.n, tc.refs); err == nil || trace != nil || r.Counter() != 208 {
			t.Fatal("bad draw advanced position")
		}
	}
	r = kernel.NewRNG([32]byte{}, ^uint64(0))
	if _, _, err := r.Draw(6, refs); err == nil || r.Counter() != ^uint64(0) {
		t.Fatal("counter wrapped")
	}
}

func TestVersionPins(t *testing.T) {
	v := kernel.Versions{Game: "G", GameBuild: "G1", ProviderBuild: "P", Data: "D", Index: "I", Ledger: "L", Config: "C", Storage: "S", Canon: "canon-v1", RNG: "rng-v1"}
	if !v.Matches(v) {
		t.Fatal("current build")
	}
	for i := 0; i < reflect.TypeOf(v).NumField(); i++ {
		missing := v
		reflect.ValueOf(&missing).Elem().Field(i).SetString("")
		if missing.Matches(missing) || v.Matches(missing) {
			t.Fatal("accepted missing pin")
		}
		changed := missing
		reflect.ValueOf(&changed).Elem().Field(i).SetString("changed")
		if v.Matches(changed) {
			t.Fatal("accepted mismatched pin")
		}
	}
}
