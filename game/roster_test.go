package game_test

import (
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

// Only the host knows the authoritative match roster. Check validation on
// publish, including the zero-prompts-but-not-terminal case.
func TestTurnRoster(t *testing.T) {
	for _, actor := range []string{"A", "B", ""} {
		x := spec()
		x.Setup = func(tx *game.Tx[state], _ wire.Config) error {
			return tx.Emit(game.Fact{Kind: "start", Ver: 1, RuleRef: wire.Refs{"TEST:rules#1"}, Audience: []string{}, Body: []byte("{}")})
		}
		x.Reduce = func(state, game.Fact) (state, error) { return state{1, []int{1}}, nil }
		turn := x.Turn
		x.Turn = func(s state) (*game.Turn, error) { d, err := turn(s); d.Actor = actor; return d, err }
		cfg := wire.Config{Scenario: "single", Seats: []string{"A"}}
		e, err := game.Bind(mustDefine(t, x), demo.Factory().Versions, "uncertified").Open("test", cfg, [32]byte{})
		if err != nil {
			t.Fatal(err)
		}
		out := e.Prepare(wire.Request{V: 1, Cmd: "new", Match: "test", Seat: "A", Game: "DEMO", Config: &cfg, CommandID: "roster_test_0001"}, nil)
		if actor == "A" {
			if !out.Result.OK || out.Publish == nil || out.Publish() != nil {
				t.Fatal("control", out.Result.Reject)
			}
		} else if out.Result.Reject == nil || out.Result.Reject.Code != "PROVIDER_FAULT" || out.Publish != nil || out.Step != nil {
			t.Fatal("accepted idle table", out.Result.Reject)
		}
	}
}

func TestShapeIsNotPermission(t *testing.T) {
	x := spec()
	allow := []string{"a", "b"}
	x.Shapes = []game.Shape{{Namespace: "event", Kind: "dealt", Fields: []game.Field{{Name: "card", Check: game.OneOf(allow...)}}}}
	p := mustDefine(t, x)
	allow[0] = "private"
	if !p.Allow("event", "dealt", wire.Fields{"card": "a"}) || p.Allow("event", "dealt", wire.Fields{"card": "private"}) {
		t.Fatal("mutable catalog")
	}
	if v, err := p.Redact(game.Fact{Kind: "dealt", Audience: []string{"A"}}, "B"); err != nil || v != nil {
		t.Fatal("catalog bypassed projection")
	}
}
