package im_test

import (
	"bge.invalid/engine/toolkit/im"
	"encoding/json"
	"math/rand/v2"
	"slices"
	"testing"
)

func TestPageBoundaries(t *testing.T) {
	base := make([]int, 4096)
	for i := range base {
		base[i] = i
	}
	v := im.VecFrom(base)
	rng := rand.New(rand.NewPCG(2, 3))
	for _, lo := range []int{0, 1, 63, 64, 65, 127, 128, 1999, 4031, 4096} {
		for _, size := range []int{0, 1, 2, 63, 64, 65, 127, 128, 129, 130, 255, 512, 4096} {
			hi := min(len(base), lo+size)
			sub := v.Sub(lo, hi)
			want := slices.Clone(base[lo:hi])
			for _, n := range []int{0, 1, 63, 64, 65, 201} {
				extra := slices.Clone(base[:n])
				got := sub.Append(extra...)
				ref := append(slices.Clone(want), extra...)
				clear(extra)
				if !got.Equal(im.VecFrom(ref)) || !slices.Equal(got.Slice(), ref) {
					t.Fatalf("append to %d:%d by %d", lo, hi, n)
				}
				if len(ref) == 0 {
					continue
				}
				j := rng.IntN(len(ref))
				changed := got.Set(j, -1)
				if changed.At(j) != -1 || got.At(j) != ref[j] || !changed.Delete(j).Equal(got.Delete(j)) || !got.Insert(j, -1).Delete(j).Equal(got) {
					t.Fatal("page update")
				}
				left := rng.IntN(j + 1)
				if !slices.Equal(got.Sub(left, j+1).Append(-1).Slice(), append(slices.Clone(ref[left:j+1]), -1)) {
					t.Fatal("nested sub")
				}
				if !slices.Equal(sub.Slice(), want) || !slices.Equal(v.Slice(), base) {
					t.Fatal("earlier version changed")
				}
			}
		}
	}
	raw, err := json.Marshal(v)
	var w im.Vec[int]
	if err != nil || json.Unmarshal(raw, &w) != nil || !v.Equal(w) {
		t.Fatal("paged JSON")
	}
}

// A decoder can retain its receiver. A later write must affect only its
// temporary destination, never the new or previously published vector.
type hostile int

var retained *hostile

func (x *hostile) UnmarshalJSON([]byte) error   { *x = 42; retained = x; return nil }
func (x *hostile) MarshalJSON() ([]byte, error) { *x = 99; return []byte("99"), nil }

func TestJSONAddresses(t *testing.T) {
	v := im.VecOf[hostile](7)
	old := v
	if err := json.Unmarshal([]byte("[1]"), &v); err != nil {
		t.Fatal(err)
	}
	*retained = 100
	if _, err := json.Marshal(v); err != nil || v.At(0) != 42 || old.At(0) != 7 {
		t.Fatal("codec aliased a vector")
	}
	var m im.Map[int, hostile]
	if err := json.Unmarshal([]byte("[[1,0]]"), &m); err != nil {
		t.Fatal(err)
	}
	*retained = 100
	if x, _ := m.Get(1); x != 42 {
		t.Fatal("codec aliased a map")
	}
	var s im.Set[hostile]
	if err := json.Unmarshal([]byte("[1]"), &s); err != nil {
		t.Fatal(err)
	}
	*retained = 100
	if !s.Has(42) {
		t.Fatal("codec aliased a set")
	}
	var o im.Opt[hostile]
	if err := json.Unmarshal([]byte("1"), &o); err != nil {
		t.Fatal(err)
	}
	*retained = 100
	if o.Or(0) != 42 {
		t.Fatal("codec aliased an option")
	}
	retained = nil
}
