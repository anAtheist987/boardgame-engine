package game_test

import (
	"bytes"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/toolkit/im"
)

// A deliberately invalid choice of snapshot schema. The type proof and
// exact byte round trip both succeed. A private view and continuation
// witness the loss on the first pack.
func TestPersistentFirstPackLoss(t *testing.T) {
	type badState struct {
		Version int
		hand    im.Vec[string]
	}
	c := game.Persistent(func(badState) error { return nil })
	before := badState{Version: 1, hand: im.VecOf("private")}
	b, err := c.Encode(before)
	if err != nil {
		t.Fatal(err)
	}
	after, err := c.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := c.Encode(after)
	if err != nil || !bytes.Equal(b, b2) {
		t.Fatal("expected stable bytes")
	}
	canPlay := func(s badState) bool { return s.hand.Len() > 0 }
	if !canPlay(before) || canPlay(after) || before.hand.Len() == after.hand.Len() {
		t.Fatal("loss detector is blind")
	}
}
