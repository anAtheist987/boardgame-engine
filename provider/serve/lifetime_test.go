package serve

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/game"
	"bge.invalid/engine/provider/examples"
	"bge.invalid/engine/provider/proto"
	"bge.invalid/engine/wire"
)

type transactionProbe struct {
	examples.Demo
	apply func(*game.Tx[string]) error
}

func (p transactionProbe) Apply(tx *game.Tx[string], _, _ string, _ wire.Action) error {
	return p.apply(tx)
}

// A provider can recover a panic or run code during SDK error inspection.
// Neither should let it send a callback or conceal a failed transaction.
func attemptRead(tx *game.Tx[string]) (panicked bool) {
	defer func() { panicked = recover() == proto.ErrProtocol }()
	tx.Read()
	return false
}

type lateUnwrap struct {
	err error
	tx  *game.Tx[string]
}

func (w lateUnwrap) Error() string { return "wrapped" }
func (w lateUnwrap) Unwrap() error {
	attemptRead(w.tx)
	return w.err
}

func TestTransactionLifetime(t *testing.T) {
	f := demo.Factory()
	info := Info{Version: 1, Versions: f.Versions, Privacy: f.Privacy}
	const hello = `{"id":1,"op":"hello","args":{}}` + "\n"
	const apply = `{"id":2,"op":"apply","args":{"seat":"A","key":"finish","action":{"kind":"finish","path":[{"name":"kind","ids":["finish"]}]}}}` + "\n"
	const stop = `{"cb":1,"ok":false,"stop":true}` + "\n"
	const bye = `{"id":3,"op":"bye","args":{}}` + "\n"
	for _, mode := range []string{"wrapped-stop", "caught-read", "late-unwrap", "panic", "cross-call", "bad-draw"} {
		t.Run(mode, func(t *testing.T) {
			var saved *game.Tx[string]
			var out bytes.Buffer
			input := hello + apply + stop + bye
			wantLines := 2 // hello and draw, then fail closed
			switch mode {
			case "wrapped-stop":
				wantLines = 4
			case "cross-call":
				input = hello + apply + strings.Replace(apply, `"id":2`, `"id":3`, 1) + strings.Replace(bye, `"id":3`, `"id":4`, 1)
			case "panic":
				wantLines = 1
			case "bad-draw":
				input = strings.Replace(input, stop, `{"cb":1,"ok":true,"ret":{"value":9}}`+"\n", 1)
			}
			p := transactionProbe{apply: func(tx *game.Tx[string]) error {
				if saved != nil {
					attemptRead(saved)
					return nil
				}
				copy := *tx
				saved = &copy
				switch mode {
				case "panic":
					panic("private")
				case "cross-call":
					return nil
				case "bad-draw":
					defer func() { recover() }()
				}
				_, err := tx.Draw(9, wire.Refs{"DEMO:rules#1"})
				switch mode {
				case "caught-read":
					attemptRead(tx)
				case "late-unwrap":
					return lateUnwrap{err, tx}
				case "wrapped-stop":
					return fmt.Errorf("stop: %w", err)
				}
				return err
			}}
			err := Serve[string](p, info, strings.NewReader(input), &out)
			if mode == "wrapped-stop" {
				if err != nil || !strings.Contains(out.String(), `"stopped":true`) {
					t.Fatal("valid stop refused")
				}
			} else if err != proto.ErrProtocol {
				t.Fatal("invalid transaction accepted")
			}
			if saved == nil || !attemptRead(saved) || strings.Count(out.String(), "\n") != wantLines || strings.Contains(out.String(), `"call":"read"`) {
				t.Fatal("transaction escaped its call or wrote after failure")
			}
		})
	}
}
