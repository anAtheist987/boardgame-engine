package serve

import (
	"bytes"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/game"
	"bge.invalid/engine/provider/examples"
	"bge.invalid/engine/provider/proto"
	"bge.invalid/engine/wire"
)

// A third seat makes a partial traversal distinguishable from both legal
// modes. Return no events so the test isolates who was asked to redact.
type audienceProbe struct{ transactionProbe }

func (audienceProbe) Reduce(p string, _ game.Fact) (string, error)         { return p, nil }
func (audienceProbe) Redact(game.Fact, string) (*wire.VisibleEvent, error) { return nil, nil }

func TestEmitAudience(t *testing.T) {
	f := demo.Factory()
	info := Info{Version: 1, Versions: f.Versions, Privacy: f.Privacy}
	fact := game.Fact{Kind: "notice", Ver: 1, RuleRef: wire.Refs{"DEMO:rules#1"}, Audience: []string{"A", "B", "C"}, Body: []byte("{}")}
	state, err := (examples.Demo{}).Encode("play")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		first, second string
		valid         bool
	}{
		{"ABC", "ABC", true}, {"B", "B", true},
		{"", "B", false}, {"A", "ABC", false}, {"AB", "ABC", false},
		{"AC", "ABC", false}, {"BC", "B", false}, {"CBA", "ABC", false},
		{"BB", "B", false}, {"ABC", "B", false}, {"B", "ABC", false},
	} {
		t.Run(tc.first+"-"+tc.second, func(t *testing.T) {
			var in, out bytes.Buffer
			writer := proto.New(nil, &in)
			var id int64
			send := func(m proto.Message) {
				if err := writer.Write(m); err != nil {
					t.Fatal(err)
				}
			}
			request := func(op string, args any) {
				id++
				send(proto.Message{ID: id, Op: op, Args: pack(args)})
			}
			request("hello", proto.Empty{})
			request("apply", proto.Apply{Seat: "B", Key: "finish", Action: wire.Action{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}}})
			for i, seats := range []string{tc.first, tc.second} {
				request("reduce", proto.Reduce{State: state, Fact: fact})
				for _, s := range seats {
					request("redact", proto.Redact{Seat: string(s), Fact: fact})
				}
				send(proto.Message{CB: int64(i + 1), OK: proto.Bool(true), Ret: pack(proto.Empty{})})
			}
			request("bye", proto.Empty{})
			p := audienceProbe{transactionProbe{apply: func(tx *game.Tx[string]) error {
				if err := tx.Emit(fact); err != nil {
					return err
				}
				return tx.Emit(fact)
			}}}
			err := Serve[string](p, info, &in, &out)
			if (err == nil) != tc.valid {
				t.Fatal("incorrect redaction traversal", err)
			}
		})
	}
}
