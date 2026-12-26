package im_test

import (
	"testing"

	"bge.invalid/engine/toolkit/im"
)

// The hook itself is callable by a provider. Attack the returned arrays
// before checking every earlier version, including the hidden page suffix.
func TestSnapshotAliases(t *testing.T) {
	v := im.VecFrom(make([]int, 160)).Set(95, 7)
	page := v.Sub(31, 96)
	s := im.SetOf("A", "B")
	m := im.MapFrom(map[string]im.Vec[int]{"A": page})
	o := im.Some(m)
	p := o.CanonicalValue().(im.Map[string, im.Vec[int]]).CanonicalValue().([][2]any)
	p[0][0] = "bad"
	arr := p[0][1].(im.Vec[int]).CanonicalValue().([]int)
	arr[64] = 42
	p[0][1] = nil
	s.CanonicalValue().([]string)[0] = "bad"
	page.Append(99).CanonicalValue().([]int)[0] = 42
	next, _ := o.Get()
	w, ok := next.Get("A")
	if !ok || w.At(64) != 7 || v.At(96) != 0 || !s.Has("A") || page.At(0) != 0 {
		t.Fatal("mutable backing escaped")
	}
}
