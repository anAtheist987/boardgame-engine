package game_test

import (
	"errors"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

func TestCheckCodec(t *testing.T) {
	seats := []string{"A", "B", "C"}
	tape := [][]game.Fact{{{Kind: "deal"}}, {{Kind: "wait"}}, {{Kind: "reveal"}}}
	for _, mode := range []string{"ok", "private", "future", "context", "options"} {
		x := spec()
		x.Reduce = func(s state, f game.Fact) (state, error) {
			switch f.Kind {
			case "deal":
				return state{1, []int{7}}, nil
			case "wait":
				return s, nil
			case "reveal":
				if mode == "future" && len(s.Items) == 0 {
					return s, errors.New("lost card")
				}
				return state{1, nil}, nil
			}
			return s, errors.New("unexpected fact")
		}
		turn := x.Turn
		x.Turn = func(s state) (*game.Turn, error) {
			d, _ := turn(state{1, []int{1}})
			if mode == "context" && len(s.Items) > 0 {
				d.Decision.Context = "secret"
			}
			return d, nil
		}
		x.Observe = func(s state, seat string) (wire.View, error) {
			if seat == "C" && (mode == "private" || mode == "ok") && len(s.Items) > 0 {
				return wire.View{Entities: []wire.Entity{{ID: "hidden", Kind: "card"}}}, nil
			}
			return wire.View{}, nil
		}
		x.Expand = func(s state, _, _, _ string, _ wire.Path, _ *string) (wire.ActionNode, error) {
			id := "pass"
			if mode == "options" && len(s.Items) > 0 {
				id = "play"
			}
			return wire.ActionNode{Options: []wire.Option{{ID: id}}}, nil
		}
		if mode != "ok" {
			x.Codec = game.Snapshot(func(s state) (int, error) { return s.Version, nil }, func(v int) (state, error) { return state{Version: v}, nil })
		}
		p := mustDefine(t, x)
		raw, err := p.Encode(state{1, []int{7}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Decode(raw); err != nil {
			t.Fatal("control should pass re-encoding", err)
		}
		if err := game.CheckCodec(p, seats, tape...); (err == nil) != (mode == "ok") {
			t.Fatal(mode, err)
		}
	}
	for _, seats := range [][]string{nil, {"A", "A"}, {"bad id"}} {
		if game.CheckCodec(mustDefine(t, spec()), seats, tape...) == nil {
			t.Fatal("invalid roster")
		}
	}
	if game.CheckCodec(mustDefine(t, spec()), seats) == nil {
		t.Fatal("empty tape")
	}
}
