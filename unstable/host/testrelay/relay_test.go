//go:build bge_test

package testrelay

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"bge.invalid/engine/seat/launcher"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/kernel/wire"
)

func TestTableRolePolicy(t *testing.T) {
	for _, role := range []launcher.Role{launcher.Principal, launcher.Delegate, "fixture"} {
		t.Run(string(role), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var calls atomic.Int32
			upstream := func(context.Context, wire.Request) wire.Response {
				calls.Add(1)
				return wire.Failure("UNSUPPORTED")
			}
			var r *Relay
			var err error
			if role == "fixture" {
				r, err = Start(ctx, "m1", "A", upstream)
			} else {
				expires, _ := ctx.Deadline()
				r, err = StartBound(ctx, launcher.Binding{
					Match: "m1", Seat: "A", Role: role, Revoked: ctx.Done(), Expires: expires,
				}, upstream)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			c, err := transport.Dial(ctx, r.Endpoint())
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			for _, op := range []string{"status", "activity", "configure", "revoke", "send"} {
				req := wire.Request{V: 1, Cmd: "table", Match: "m1", Seat: "A", Op: op}
				if req.IsWrite() {
					req.CommandID = "relay_regression_" + op
				}
				switch op {
				case "activity":
					req.Input = "touch"
				case "configure":
					req.Policy = &wire.Policy{Level: "L2", Enabled: true, Overrides: map[string]string{}, Orders: []wire.Order{}}
				case "send":
					req.Channel, req.Window, req.Text = "room", "window", "discard"
				}
				want, count := "NOT_YOURS", int32(0)
				if op == "status" || (role == launcher.Principal && op != "send") {
					want, count = "UNSUPPORTED", 1
				}
				before := calls.Load()
				reply := c.Call(ctx, req)
				got := calls.Load() - before
				if reply.Reject == nil || reply.Reject.Code != want || got != count {
					t.Errorf("%s: exit %d, upstream calls %d, want %s and %d calls", op, reply.ExitCode(), got, want, count)
				}
			}
		})
	}
}
