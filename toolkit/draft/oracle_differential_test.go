package draft_test

import (
	"bytes"
	"errors"
	"flag"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/actiontree"
	"bge.invalid/engine/toolkit/draft"
	"bge.invalid/engine/toolkit/im"
	"bge.invalid/engine/toolkit/secret"
)

func TestStateProof(t *testing.T) {
	if err := im.ProofOf[secret.Store](); err != nil {
		t.Error(err)
	}
	if err := im.ProofOf[draft.Sheet](); err != nil {
		t.Error(err)
	}
	if err := im.ProofOf[actiontree.Choice](); err != nil {
		t.Error(err)
	}
	// Callback-bearing action builders belong outside the state graph.
	if im.ProofOf[actiontree.Tree]() == nil || im.ProofOf[actiontree.Branch]() == nil ||
		im.ProofOf[Store]() == nil || im.ProofOf[Sheet]() == nil {
		t.Fatal("accepted mutable type")
	}
}

var plant = flag.String("im-plant", "", "negative control: byte, accept or audience")

func iterations() int {
	if testing.Short() {
		return 1000
	}
	return 500_000 // one operation and one raw input per iteration per codec
}

type encoder interface{ Encode() ([]byte, error) }

func compareBytes(t *testing.T, i int, old, next encoder) []byte {
	a, err := old.Encode()
	b, other := next.Encode()
	if *plant == "byte" && len(b) > 0 {
		b[0] ^= 1
	}
	if err != nil || other != nil || !bytes.Equal(a, b) {
		t.Fatalf("checkpoint divergence at %d", i)
	}
	return a
}
func sameError(a, b error) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Error() == b.Error()
}

// Include exact snapshots, valid JSON with invalid schema or noncanonical
// spelling, arbitrary bytes, and edits within actual nested checkpoints.
func mutate(r *rand.Rand, a []byte) []byte {
	j := r.IntN(len(a))
	switch r.IntN(10) {
	case 0:
		return a
	case 1:
		return a[:j]
	case 2:
		return append(a, ' ')
	case 3:
		return slices.Delete(a, j, j+1)
	case 4:
		return slices.Insert(a, j, a[j])
	case 5:
		return bytes.Replace(a, []byte(`"v":1`), []byte(`"v":1,"v":1`), 1)
	case 6:
		b := make([]byte, r.IntN(128))
		for i := range b {
			b[i] = byte(r.Uint32())
		}
		return b
	case 7:
		a[j] = byte('0' + r.IntN(10))
	default:
		a[j] ^= byte(1 + r.IntN(255))
	}
	return a
}
func checkDecode(t *testing.T, i int, raw []byte, old, next encoder, a, b error) {
	if *plant == "accept" && b != nil {
		b = nil
	}
	if !sameError(a, b) {
		t.Fatalf("acceptance divergence at %d", i)
	}
	if a == nil && !bytes.Equal(raw, compareBytes(t, i, old, next)) {
		t.Fatalf("noncanonical input at %d", i)
	}
}
func allow(wire.Stop) error { return nil }
func halt(wire.Stop) error  { return errors.New("stop") }

func TestStoreDifferential(t *testing.T) {
	r := rand.New(rand.NewPCG(21, 49))
	refs := wire.Refs{"DEMO:rules#1"}
	var old Store
	var next secret.Store
	for i := range iterations() {
		if i%9 == 0 {
			old, next = Store{}, secret.Store{}
		}
		key := Key{[]string{"A", "B"}[r.IntN(2)], "k" + strconv.Itoa(r.IntN(3))}
		seat := []string{"A", "B", "C"}[r.IntN(3)]
		var a, b error
		if r.IntN(3) == 0 {
			to := []string{seat, "B", seat}
			if r.IntN(7) == 0 {
				to[1] = "!"
			}
			cross := allow
			if r.IntN(9) == 0 {
				cross = halt
			}
			old, a = old.Reveal(cross, refs, func() []Grant { return []Grant{{key, to}} })
			next, b = next.Reveal(cross, refs, func() []secret.Grant { return []secret.Grant{{Key: secret.Key(key), To: to}} })
			to[0] = "changed"
		} else {
			x := r.Int()
			values := []any{int8(x), int16(x), int32(x), x % 1000, int64(wire.MaxInt), -int64(wire.MaxInt), false, "<a>\n\u2603", nil, uint(1), int64(wire.MaxInt) + 1}
			f := wire.Fields{"n": values[r.IntN(len(values))], "flag": x%2 == 0, "id": strconv.Itoa(x)}
			if r.IntN(9) == 0 {
				f = nil
			}
			old, a = old.Put(key, f)
			next, b = next.Put(secret.Key(key), f)
			if f != nil {
				f["id"] = "changed"
			}
		}
		if !sameError(a, b) {
			t.Fatalf("operation divergence at %d", i)
		}
		p, ok := old.Lookup(seat, key)
		q, got := next.Lookup(seat, secret.Key(key))
		if *plant == "audience" {
			got = !got
		}
		if ok != got || p.Key != Key(q.Key) || !reflect.DeepEqual(p.Fields, q.Fields) {
			t.Fatalf("audience divergence at %d", i)
		}
		if got {
			q.Fields["n"] = "changed"
		}
		raw := mutate(r, compareBytes(t, i, old, next))
		u, a := decodeStore(raw)
		v, b := secret.Decode(raw)
		checkDecode(t, i, raw, u, v, a, b)
	}
}

func TestSheetDifferential(t *testing.T) {
	r := rand.New(rand.NewPCG(71, 93))
	refs := wire.Refs{"DEMO:rules#1"}
	entry := func(id string, path wire.Path) (string, *wire.Reject) { return "p" + id[1:], nil }
	ro := Rules{RuleRef: refs, Entry: entry, Joint: func([]Item) *wire.Reject { return nil }}
	rn := draft.Rules{RuleRef: refs, Entry: entry, Joint: func([]draft.Item) *wire.Reject { return nil }}
	var old Sheet
	var next draft.Sheet
	for i := range iterations() {
		if i%12 == 0 {
			old, _ = New("A", "edits@1")
			next, _ = draft.New("A", "edits@1")
		}
		id := strconv.Itoa(r.IntN(4))
		basis := old.basis()
		if r.IntN(15) == 0 {
			basis = "edits@0"
		}
		seat := "A"
		if r.IntN(17) == 0 {
			seat = "B"
		}
		cross := allow
		if r.IntN(10) == 0 {
			cross = halt
		}
		var a, b error
		switch op := r.IntN(10); op {
		case 0:
			old, a = old.Reopen(seat)
			next, b = next.Reopen(seat)
		case 1, 2:
			to := []string{"B", "C"}
			old, a = old.Reveal(cross, refs, "p"+id, to)
			next, b = next.Reveal(cross, refs, "p"+id, to)
		default:
			kind := "draft.add"
			if op == 3 {
				kind = "draft.remove"
			} else if op == 4 {
				kind = "draft.seal"
			}
			act := wire.Action{Kind: kind, Path: wire.Path{{Name: "kind", IDs: []string{kind}}}}
			if kind != "draft.seal" {
				act.Path = append(act.Path, wire.Step{Name: "itemId", IDs: []string{"i" + id}})
			}
			n := int64(r.IntN(1000) - 500)
			if kind == "draft.add" && op != 5 {
				ids := []string{"x", "y"}
				if op == 6 {
					ids = []string{}
				} else if op == 7 {
					ids[1] = "x"
				}
				act.Path = append(act.Path, wire.Step{Name: "amount", Number: &n}, wire.Step{Name: "cards", IDs: ids})
			}
			var ra, rb *wire.Reject
			old, ra, a = old.Apply(seat, basis, act, ro, cross)
			next, rb, b = next.Apply(seat, basis, act, rn, cross)
			if !reflect.DeepEqual(ra, rb) {
				t.Fatalf("rejection divergence at %d", i)
			}
			n = 9999
		}
		if !sameError(a, b) {
			t.Fatalf("operation divergence at %d", i)
		}
		x, _ := old.Observe("A")
		y, _ := next.Observe("A")
		if x.Basis != y.Basis || x.Sealed != y.Sealed || len(x.Items) != len(y.Items) || !reflect.DeepEqual(old.ObservePart("B", "p"+id), next.ObservePart("B", "p"+id)) {
			t.Fatalf("view divergence at %d", i)
		}
		for j, v := range y.Items {
			if !reflect.DeepEqual(Item(v), x.Items[j]) {
				t.Fatalf("item divergence at %d", i)
			}
			for _, s := range v.Slots {
				if s.Number != nil {
					*s.Number = 42
				}
				if len(s.IDs) > 0 {
					s.IDs[0] = "changed"
				}
			}
		}
		raw := mutate(r, compareBytes(t, i, old, next))
		u, a := Decode(raw)
		v, b := draft.Decode(raw)
		checkDecode(t, i, raw, u, v, a, b)
	}
}
