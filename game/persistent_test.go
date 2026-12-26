package game_test

import (
	"bytes"
	"errors"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/toolkit/im"
)

func TestPersistent(t *testing.T) {
	type snap struct {
		A im.Map[int, im.Opt[im.Vec[byte]]]
		B im.Set[int]
		V int
	}
	c := game.Persistent(func(s snap) error {
		if s.V != 1 {
			return errors.New("version")
		}
		return nil
	})
	good := []byte(`{"A":[[1,null],[2,[255,0]]],"B":[0,1],"V":1}`)
	s, err := c.Decode(good)
	if err != nil {
		t.Fatal(err)
	}
	x, ok := s.A.Get(2)
	if !ok || x.Or(im.Vec[byte]{}).At(0) != 255 || !s.B.Has(1) {
		t.Fatal("missing payload")
	}
	b, err := c.Encode(s)
	if err != nil || !bytes.Equal(b, good) {
		t.Fatal("changed bytes")
	}
	for _, change := range [][2]string{{"1,null", "2,null"}, {"2,[", "0,["}, {"255", "256"}, {"255", "null"}, {"null", "{}"}, {"[0,1]", "[1,0]"}, {"[0,1]", "[1,1]"}, {"[0,1]", "null"}, {"V\":1", "V\":2"}, {"\"B\"", "\"b\""}, {"{", "{ "}, {"{", `{"B":[],`}, {"{", `{"X":0,`}} {
		bad := bytes.Replace(good, []byte(change[0]), []byte(change[1]), 1)
		if _, err := c.Decode(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if game.Persistent(func([]int) error { return nil }).Decode != nil || game.Persistent[snap](nil).Encode != nil {
		t.Fatal("selected invalid codec")
	}
}
