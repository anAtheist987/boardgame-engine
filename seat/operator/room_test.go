package operator_test

import (
	"bge.invalid/engine/internal/testroom"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/table"
	"context"
	"testing"
	"time"
)

func openRoom(t *testing.T, ctx context.Context, match string, seats []string) *managedHost {
	t.Helper()
	factory := testroom.Factory()
	srv, err := host.Open(ctx, t.TempDir(), factory)
	if err != nil {
		t.Fatal(err)
	}
	mh := &managedHost{srv: srv}
	t.Cleanup(func() {
		if err := mh.Close(); err != nil {
			t.Error(err)
		}
	})
	grant, code := srv.Grant(table.Binding{Match: match, Seat: seats[0], Role: table.Principal, Create: true}, time.Minute)
	if code != "" {
		t.Fatal(code)
	}
	defer srv.Revoke(grant)
	r := srv.Handler(grant)(ctx, wire.Request{V: 1, Cmd: "new", Game: "ROOM", Match: match, Seat: seats[0],
		CommandID: "room_create_0001", Config: &wire.Config{Scenario: "stationary", Seats: seats, Variants: wire.Fields{}}})
	if !r.OK || r.Receipt == nil {
		t.Fatalf("room setup failed: %v", r.Reject)
	}
	return mh
}
