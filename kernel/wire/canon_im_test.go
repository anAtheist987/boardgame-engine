package wire

import (
	"bytes"
	"reflect"
	"testing"

	"bge.invalid/engine/toolkit/im"
)

type Vec[T any] struct{ Value T }

func (Vec[T]) CanonicalValue() any { panic("foreign hook") }

func TestPersistentCanonical(t *testing.T) {
	type row struct {
		Field [1]im.Opt[im.Map[int, im.Vec[im.Set[string]]]]
	}
	var r row
	r.Field[0] = im.Some(im.MapFrom(map[int]im.Vec[im.Set[string]]{
		9: {}, -1: im.VecOf(im.SetOf("b", "a", "b")),
	}))
	type promoted struct {
		im.Vec[int]
		Other string
	}
	v := im.VecOf(1, 2)
	var ptr *im.Vec[int]
	for _, tc := range []struct{ value, snapshot any }{
		{im.Vec[int]{}, []int(nil)}, {im.Set[string]{}, []string(nil)},
		{im.Map[string, int]{}, [][2]any(nil)}, {im.Opt[int]{}, nil},
		{im.Some(0), 0}, {im.Some(false), false}, {im.VecOf(byte(255)), []int{255}},
		{im.SetOf(3, 3, 1), []int{1, 3}}, {&v, []int{1, 2}}, {ptr, nil},
		{[]any{map[string]row{"k": r}}, []any{map[string]any{"k": map[string]any{"Field": []any{[][2]any{{-1, [][]string{{"a", "b"}}}, {9, [][]string{}}}}}}}},
		{im.VecOf(im.Opt[int]{}, im.Some(42)), []any{nil, 42}},
		{im.Some(map[string]int(nil)), map[string]int(nil)},
		{im.VecOf(Track{ID: "x", Max: 2}), []Track{{ID: "x", Max: 2}}},
		{Vec[int]{7}, map[string]int{"Value": 7}},
		{promoted{v, "ok"}, map[string]any{"Other": "ok", "Vec": []int{1, 2}}},
		{im.VecOf("\xff"), []string{"\xff"}},
		{im.Some(im.MapFrom(map[string]int{"\xff": 1})), [][2]any{{"\xff", 1}}},
		{im.SetOf(int64(MaxInt + 1)), []int64{MaxInt + 1}},
		{im.Some(3.5), 3.5},
	} {
		want, err := refCanonical(tc.snapshot)
		for _, mode := range []string{"generated", "owned", "local", "field"} {
			e := newEncoder()
			var got []byte
			var fail error
			switch mode {
			case "generated":
				got, fail = Canonical(tc.value)
			case "owned":
				got, fail = newPlans(reflect.TypeOf(tc.value)).canonical(tc.value)
			case "local":
				e.reflectOnly = true
				got, fail = e.value(nil, reflect.ValueOf(tc.value), 0)
			case "field":
				w := e.writer(nil, 0)
				w.field(`"x":`, reflect.ValueOf(tc.value))
				fail = w.err
				if fail == nil {
					got = w.dst[len(`{"x":`):]
				}
			}
			if (err == nil) != (fail == nil) || err == nil && !bytes.Equal(got, want) {
				t.Fatalf("%s %T got %s %v want %s %v", mode, tc.value, got, fail, want, err)
			}
		}
	}
}

func TestPersistentDepth(t *testing.T) {
	for _, x := range []any{im.Some(1), im.None[string](), im.Set[int]{}, im.Vec[int]{}} {
		for _, depth := range []int{maxDepth - 1, maxDepth} {
			_, err := newEncoder().value(nil, reflect.ValueOf(x), depth)
			if (err != nil) != (depth == maxDepth) {
				t.Fatalf("%T at %d: %v", x, depth, err)
			}
		}
	}
	var x any = im.Some(1)
	for range maxDepth / 2 {
		x = []any{x}
	}
	if _, err := Canonical(x); err == nil {
		t.Fatal("container bypassed depth bound")
	}
}
