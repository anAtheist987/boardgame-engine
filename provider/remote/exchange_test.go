package remote

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"bge.invalid/engine/provider/proto"
)

// Drive the engine receiver independently of the SDK. A child disconnect
// cannot stand in for a rejected message: check exactly which callbacks ran,
// with a valid completion waiting behind each out-of-order packet.
func TestCallbackStack(t *testing.T) {
	const read = `{"cb":3,"parent":7,"call":"read","args":{}}` + "\n"
	const draw = `{"cb":3,"parent":7,"call":"draw","args":{"bound":2,"ruleRef":["DEMO:rules#1"]}}` + "\n"
	const stopped = `{"id":7,"ok":false,"stopped":true}` + "\n"
	const success = `{"id":7,"ok":true,"ret":{}}` + "\n"
	const emit = `{"cb":3,"parent":7,"call":"emit","args":{}}` + "\n"
	const reduced = `{"id":8,"ok":true,"ret":{}}` + "\n"
	const next = `{"cb":4,"parent":7,"call":"read","args":{}}` + "\n"
	stop := errors.New("private stop")
	for _, tc := range []struct {
		name, input, calls string
		want               error
	}{
		{"valid", read + success, "read", nil},
		{"stopped", draw + stopped, "draw", stop},
		{"nested", emit + reduced + next + success, "emit read", nil},
		{"previous-parent", strings.Replace(read, `"parent":7`, `"parent":2`, 1) + success, "", proto.ErrProtocol},
		{"previous-reply", strings.Replace(success, `"id":7`, `"id":2`, 1) + success, "", proto.ErrProtocol},
		{"reused-callback", read + read + success, "read", proto.ErrProtocol},
		{"early-outer-reply", emit + success + reduced + success, "emit", proto.ErrProtocol},
		{"late-inner-reply", emit + reduced + reduced + success, "emit", proto.ErrProtocol},
		{"nested-parent", emit + reduced + strings.Replace(next, `"parent":7`, `"parent":8`, 1) + success, "emit", proto.ErrProtocol},
		{"nested-callback", emit + next + reduced + success, "emit", proto.ErrProtocol},
		{"success-after-stop", draw + success, "draw", proto.ErrProtocol},
		{"reject-after-stop", draw + `{"id":7,"ok":false,"reject":{"code":"ILLEGAL_ACTION","ruleRef":["DEMO:rules#1"]}}` + "\n", "draw", proto.ErrProtocol},
		{"late-stop", draw + strings.Replace(stopped, `"id":7`, `"id":2`, 1) + stopped, "draw", proto.ErrProtocol},
		{"callback-after-stop", draw + next + stopped, "draw", proto.ErrProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := process{id: 6, cb: 2, conn: proto.New(strings.NewReader(tc.input), new(bytes.Buffer))}
			var calls []string
			cb := func(m proto.Message) error {
				calls = append(calls, m.Call)
				switch m.Call {
				case "draw":
					return stop
				case "emit":
					return p.exchange("reduce", proto.Empty{}, &proto.Empty{}, nil)
				}
				return nil
			}
			got := func() (err error) {
				defer func() {
					if r := recover(); r != nil {
						if r != proto.ErrProtocol {
							panic(r)
						}
						err = proto.ErrProtocol
					}
				}()
				return p.exchange("apply", proto.Empty{}, &proto.Empty{}, cb)
			}()
			if got != tc.want || strings.Join(calls, " ") != tc.calls {
				t.Fatalf("got %v with calls %v", got, calls)
			}
		})
	}
}
