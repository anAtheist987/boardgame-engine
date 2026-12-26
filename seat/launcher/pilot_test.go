package launcher

import (
	"bge.invalid/engine/kernel/wire"
	"context"
	"testing"
	"time"
)

func TestPilotOnlyUsesInitialDelegate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	t.Chdir(t.TempDir())
	start := func(role Role, rev int64) *Session {
		s, err := StartRelay(ctx, binding(role), func(context.Context, wire.Request) wire.Response { return projected(rev) })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	d := start(Delegate, 1)
	t.Setenv("BGE_ENDPOINT", d.Endpoint())
	h, err := PilotHandler()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []Role{Principal, Observer, Referee} {
		s := start(r, 2)
		t.Setenv("BGE_ENDPOINT", s.Endpoint())
		if bad, err := PilotHandler(); err == nil || bad != nil {
			t.Fatalf("pilot on %s", r)
		}
		if resp := h(ctx, view(binding(Delegate))); !resp.OK || resp.Rev != 1 {
			t.Fatal("pilot redirected or denied")
		}
	}
	d.Close()
	if resp := h(ctx, view(binding(Delegate))); resp.ExitCode() != 4 {
		t.Fatal("pilot switched after retirement")
	}
}
