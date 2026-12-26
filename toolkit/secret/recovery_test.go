package secret_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/secret"
)

func TestStoreFactRecovery(t *testing.T) {
	// Test the actual K method signature without opening a game factory.
	var tx exec.Tx[secret.Store]
	var _ secret.Boundary = tx.Boundary
	refs := wire.Refs{"DEMO:rules#1"}
	key := secret.Key{Owner: "A", ID: "leader"}
	type stored struct {
		Key   secret.Key
		Value int64
	}
	fact := func(kind string, body any) exec.Fact {
		raw, err := wire.Canonical(body)
		if err != nil {
			t.Fatal(err)
		}
		return exec.Fact{Kind: kind, Ver: 1, RuleRef: refs, Audience: []string{}, Body: raw}
	}
	facts := []exec.Fact{
		fact("stored", stored{key, wire.MaxInt}),
		fact("revealed", []secret.Grant{{Key: key, To: []string{"C", "B"}}}),
		fact("stored", stored{key, -wire.MaxInt}),
		fact("revealed", []secret.Grant{{Key: key, To: []string{"D"}}}),
	}
	reduce := func(s secret.Store, f exec.Fact) (secret.Store, error) {
		bad := errors.New("invalid private fact")
		if f.Ver != 1 || !reflect.DeepEqual(f.RuleRef, refs) {
			return s, bad
		}
		switch f.Kind {
		case "stored":
			var v stored
			if json.Unmarshal(f.Body, &v) != nil {
				return s, bad
			}
			return s.Put(v.Key, wire.Fields{"value": v.Value})
		case "revealed":
			var grants []secret.Grant
			if json.Unmarshal(f.Body, &grants) != nil {
				return s, bad
			}
			return s.Reveal(func(stop wire.Stop) error {
				if stop.Reason != "hidden" || !reflect.DeepEqual(stop.RuleRef, f.RuleRef) {
					return bad
				}
				return nil
			}, f.RuleRef, func() []secret.Grant { return grants })
		default:
			return s, bad
		}
	}
	encode := func(s secret.Store) []byte {
		data, err := s.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	var live secret.Store
	states := [][]byte{encode(live)}
	for _, f := range facts {
		var e error
		live, e = reduce(live, f)
		if e != nil {
			t.Fatal(e)
		}
		states = append(states, encode(live))
	}
	for i, checkpoint := range states {
		s, err := secret.Decode(checkpoint)
		if err != nil || !bytes.Equal(encode(s), checkpoint) {
			t.Fatal("checkpoint mismatch", i)
		}
		for _, seat := range []string{"A", "B", "C", "D"} {
			p, ok := s.Lookup(seat, key)
			want := seat == "A" && i > 0 || (seat == "C" || seat == "B") && i == 2 || seat == "D" && i == 4
			if ok != want {
				t.Fatal("changed audience", i)
			}
			value := int64(wire.MaxInt)
			if i > 2 {
				value = -wire.MaxInt
			}
			if ok && p.Fields["value"] != value {
				t.Fatal("lost exact integer")
			}
		}
		for j := i; j < len(facts); j++ {
			s, err = reduce(s, facts[j])
			if err != nil || !bytes.Equal(encode(s), states[j+1]) {
				t.Fatalf("divergence from %d at %d", i, j)
			}
		}
	}
}

func TestStrictPrivateCodec(t *testing.T) {
	key := secret.Key{Owner: "A", ID: "x"}
	var empty secret.Store
	s, e := empty.Put(key, wire.Fields{"n": int(12), "a": int8(-1), "b": int16(-2), "c": int32(-3), "str": "text", "flag": true})
	if e != nil {
		t.Fatal(e)
	}
	raw, e := s.Encode()
	if e != nil {
		t.Fatal(e)
	}
	other, e := secret.Decode(raw)
	if e != nil || !reflect.DeepEqual(s.Observe("A"), other.Observe("A")) {
		t.Fatal("scalar roundtrip")
	}
	for _, value := range []string{"null", "1.25", "-0", "1e2", "9007199254740992", "-9007199254740992", "9223372036854775808", "[]", "{}"} {
		bad := bytes.Replace(raw, []byte(`"n":12`), []byte(`"n":`+value), 1)
		if _, err := secret.Decode(bad); err == nil {
			t.Fatal("invalid value accepted", value)
		}
	}
	for _, pair := range [][2]string{
		{`"v":1`, `"v":2`}, {`"v":1`, `"v":1,"v":1`}, {`"id":"x"`, `"id":"!"`},
		{`"audience":["A"]`, `"audience":["B"]`}, {`"audience":["A"]`, `"audience":["A","A"]`},
		{`"audience":["A"]`, `"audience":["B","A"]`}, {`"str":"text"`, `"str":"\ud800"`},
		{`"owner":"A"`, `"owner":"A","unknown":0`},
	} {
		bad := bytes.Replace(raw, []byte(pair[0]), []byte(pair[1]), 1)
		if bytes.Equal(bad, raw) {
			t.Fatal("no mutation")
		}
		if out, e := secret.Decode(bad); e == nil || len(out.Observe("A")) != 0 {
			t.Fatal("invalid checkpoint accepted")
		}
	}
}
