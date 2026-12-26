package exec_test

import (
	"bytes"
	"sync"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/im"
)

func TestImmutableRace(t *testing.T) {
	source := new(handGame)
	pair := deal(t, source)
	old := source.first
	h, _ := old.Hands.Get("A")
	h = h.Append(make([]int64, 140)...)
	old.Hands = old.Hands.Put("A", h)
	before := witness(old)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// The same published state, two seats and a second match per
			// reader. Use a distinct recording provider in each second match.
			seat := old.Seats.At(i % 2)
			local := &handGame{donor: h}
			next := deal(t, local)
			for range 20 {
				v := pair.live.Prepare(wire.Request{V: 1, Match: "g", Seat: seat, Cmd: "view"}, nil)
				x := pair.live.Prepare(wire.Request{V: 1, Match: "g", Seat: "A", Cmd: "expand", Basis: "p1@1"}, nil)
				if !v.Result.OK || !x.Result.OK {
					t.Error("read failed")
					return
				}
				data, _ := pair.live.Checkpoint()
				if !bytes.Equal(pair.previous, data) {
					t.Error("drift")
					return
				}
				donor, _ := old.Hands.Get("A")
				donor.Set(i+64, 999).Sub(40, 100).Append(777).Slice()[0] = 1
				s, _ := local.Observe(old, seat)
				if s.Tracks[0].Value != old.card(seat) {
					t.Error("wrong seat")
				}
				if o := next.live.Prepare(testMove("plan", 1), nil); o.Step == nil {
					t.Error("lost donor")
					return
				}
			}
		}()
	}
	wg.Wait()
	if !before.unchanged() {
		t.Fatal("mutated through match reuse")
	}
}

func TestImmutableProofSelection(t *testing.T) {
	if im.ProofOf[state]() == nil || im.ProofOf[handState]() != nil {
		t.Fatal("wrong type boundary")
	}
	g := new(handGame)
	p := deal(t, g)
	r := wire.Request{V: 1, Match: "g", Cmd: "expand", Seat: "A", Basis: "p1@1"}
	g.decoded = 0
	if !p.live.Prepare(r, nil).Result.OK || g.decoded != 0 {
		t.Fatal("missing proven path")
	}
	if !p.copy.Prepare(r, nil).Result.OK || g.decoded != 1 {
		t.Fatal("isolation switch ineffective")
	}
	if (exec.Factory{}).Isolated().Open != nil || demo.Factory().Isolated().Versions.Game != "DEMO" {
		t.Fatal("factory drift")
	}
	// Initial serialization can erase a private field, even when every
	// later byte check passes. This field is non-authoritative here.
	bad := g.first
	bad.nonce = canary
	codec := handCodec()
	b, err := codec.Encode(bad)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := codec.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := codec.Encode(decoded)
	if err != nil || !bytes.Equal(b, b2) || decoded.nonce == bad.nonce {
		t.Fatal("lossy control")
	}
}
