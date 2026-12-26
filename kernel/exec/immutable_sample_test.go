//go:build bge_test

package exec_test

import (
	"bytes"
	"testing"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

func (p *handGame) TestResample(s handState, _ string, seed [32]byte) (handState, []string, error) {
	p.head(s)
	h, _ := s.Hands.Get("B")
	s.Hands = s.Hands.Put("B", h.Set(0, int64(seed[0])))
	return s, []string{"hand"}, nil
}

func TestImmutableSample(t *testing.T) {
	g := &handGame{watch: true}
	p := deal(t, g)
	observe := func(e exec.Engine, seat string) []byte {
		return raw(t, e.Prepare(wire.Request{V: 1, Match: "g", Seat: seat, Cmd: "view"}, nil).Result)
	}
	old := observe(p.live, "A")
	for _, e := range []exec.Engine{p.live, p.copy} {
		before := snap(t, e)
		if _, err := exec.TestResample(e, "B", [32]byte{201}); err == nil || !bytes.Equal(before, snap(t, e)) {
			t.Fatal("observer contamination")
		}
		sample, err := exec.TestResample(e, "A", [32]byte{201})
		if err != nil || !sample.Resampled || !bytes.Equal(old, observe(e, "A")) {
			t.Fatal("resample", err)
		}
	}
	x, y := p.propose(testMove("plan", 1))
	if x.Publish == nil || x.Publish() != nil || y.Publish() != nil || !bytes.Equal(snap(t, p.live), snap(t, p.copy)) {
		t.Fatal("stale live state")
	}
	b := observe(p.live, "B")
	if !bytes.Equal(b, observe(p.copy, "B")) || !bytes.Contains(b, []byte(`"value":201`)) {
		t.Fatal("lost hidden card")
	}
	g.verify(t)
}
