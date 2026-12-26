package host_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/host"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/seat"
	"bge.invalid/engine/wire"
)

func ExampleOpen() {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "operator-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	op, err := host.Open(ctx, host.Config{Dir: dir, Games: plugin.Compose(demo.Game())})
	if err != nil {
		panic(err)
	}
	defer op.Close()
	g, code := op.Grant(host.Binding{Match: "m1", Seat: "A", Role: host.Principal, Create: true}, time.Minute)
	if code != "" {
		panic(code)
	}
	defer op.Revoke(g)
	r := g.Do(ctx, wire.Request{V: 1, Cmd: "new", Match: "m1", Seat: "A", Game: "DEMO", CommandID: "demo_create_0001",
		Config: &wire.Config{Scenario: "single", Seats: []string{"A"}, Variants: wire.Fields{}}})
	fmt.Println(r.OK, r.Rev)
	// Output: true 1
}

func open(t *testing.T) *host.Operator {
	t.Helper()
	op, err := host.Open(t.Context(), host.Config{Dir: t.TempDir(), Games: plugin.Compose(demo.Game())})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := op.Close(); err != nil {
			t.Error(err)
		}
	})
	return op
}

func TestGrantScopeAndProjection(t *testing.T) {
	o := open(t)
	other := open(t)
	ctx := t.Context()
	q, _ := publicVectors(t)
	b := host.Binding{Match: "m1", Seat: "A", Role: host.Principal}
	deny := func(r wire.Response) {
		t.Helper()
		if r.ExitCode() != wire.ExitNotYours || r.Data != nil || r.Rev != 0 {
			t.Fatal("unscoped reply", r)
		}
	}
	grant := func(b host.Binding) *host.Grant {
		t.Helper()
		g, code := o.Grant(b, time.Minute)
		if code != "" || !g.Expires().After(time.Now()) {
			t.Fatal(code)
		}
		return g
	}
	deny(new(host.Grant).Do(ctx, q("view")))
	if g, code := o.Grant(b, 0); g != nil || code != "NOT_YOURS" {
		t.Fatal(code)
	}
	principal := grant(b)
	deny(principal.Do(ctx, q("new")))
	b.Create = true
	for _, role := range []host.Role{host.Observer, host.Delegate, host.Referee, "invalid"} {
		b.Role = role
		if g, code := o.Grant(b, time.Minute); g != nil || code != "NOT_YOURS" {
			t.Fatal(role, code)
		}
	}
	b.Role = host.Principal
	creator := grant(b)
	if r := creator.Do(ctx, q("new")); !r.OK {
		t.Fatal(r)
	}
	o.Revoke(creator)
	deny(creator.Do(ctx, q("new")))
	deny(principal.Do(ctx, q("new"))) // even the durable duplicate
	other.Revoke(principal)
	if r := principal.Do(ctx, q("commit")); !r.OK {
		t.Fatal(r)
	}
	why := wire.Request{V: 1, Cmd: "why", EventID: 2, Match: "m1", Seat: "A"}
	r := principal.Do(ctx, why)
	if !r.OK || r.Rev != 2 {
		t.Fatal(r)
	}
	checkWire(t, r.Data.(wire.WhyData).RuleRef, wire.Refs{"DEMO:rules#1"})
	for _, role := range []host.Role{host.Observer, host.Referee} {
		deny(grant(host.Binding{Match: "m1", Seat: "A", Role: role}).Do(ctx, why))
	}
	foreign := why
	foreign.Match = "other"
	deny(principal.Do(ctx, foreign))
	foreign.Match, foreign.Seat = "m1", "B"
	deny(principal.Do(ctx, foreign))
	missing := why
	missing.EventID++
	if r := principal.Do(ctx, missing); r.Reject == nil || r.Reject.Code != "UNKNOWN_REF" {
		t.Fatal(r)
	}
	o.Revoke(principal)
	select {
	case <-principal.Done():
	default:
		t.Fatal("revocation did not retire grant")
	}
	deny(principal.Do(ctx, why))
	deny(principal.Do(ctx, q("commit")))
}

func TestDrain(t *testing.T) {
	o := open(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	q, _ := publicVectors(t)
	b := host.Binding{Match: "m1", Seat: "A", Role: host.Principal, Create: true}
	g, code := o.Grant(b, time.Minute)
	if code != "" || !g.Do(ctx, q("new")).OK {
		t.Fatal(code)
	}
	b.Create = false
	r, code := o.Bind(ctx, b, time.Minute, nil)
	if code != "" {
		t.Fatal(code)
	}
	t.Chdir(t.TempDir())
	t.Setenv("BGE_ENDPOINT", r.Endpoint())
	c, err := seat.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if v := c.Do(ctx, q("view")); !v.OK {
		t.Fatal(v)
	}
	after := int64(1)
	done := make(chan wire.Response, 1)
	go func() {
		done <- g.Do(ctx, wire.Request{V: 1, Cmd: "wait", Match: "m1", Seat: "A", After: &after, Timeout: 60000})
	}()
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	if resp := <-done; resp.ExitCode() != wire.ExitNotYours || ctx.Err() != nil {
		t.Fatal(resp)
	}
	for _, ch := range []<-chan struct{}{r.Done(), g.Done()} {
		select {
		case <-ch:
		default:
			t.Fatal("grant or relay still live")
		}
	}
	if c.Do(ctx, q("view")).OK {
		t.Fatal("read after close")
	}
	if _, code := o.Bind(ctx, b, time.Minute, nil); code != "NOT_YOURS" {
		t.Fatal(code)
	}
	if _, code := o.Grant(b, time.Minute); code != "NOT_YOURS" {
		t.Fatal(code)
	}
}

func TestServePublicOnly(t *testing.T) {
	q, _ := publicVectors(t)
	cfg := host.Config{Dir: t.TempDir(), Games: plugin.Compose(demo.Game(), demo.Game())}
	if o, err := host.Open(t.Context(), cfg); err == nil {
		o.Close()
		t.Fatal("duplicate game")
	}
	cfg.Games = plugin.Compose(demo.Game())
	if err := host.Serve(t.Context(), cfg); err == nil {
		t.Fatal("missing endpoint")
	}
	if runtime.GOOS == "windows" {
		cfg.Endpoint = `\\.\pipe\bge-` + rand.Text()
	} else {
		dir, err := os.MkdirTemp("", "facade-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.Remove(dir)
		cfg.Endpoint = filepath.Join(dir, "seat.sock")
	}
	if o, err := host.Open(t.Context(), cfg); err == nil {
		o.Close()
		t.Fatal("silently ignored endpoint")
	}
	t.Chdir(t.TempDir())
	t.Setenv("BGE_ENDPOINT", cfg.Endpoint)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- host.Serve(ctx, cfg) }()
	var c *seat.Conn
	for c == nil {
		select {
		case err := <-done:
			t.Fatal("failed to start", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
			c, _ = seat.Dial(ctx)
		}
	}
	defer c.Close()
	for _, req := range []wire.Request{q("view"), q("new"), {V: 1, Cmd: "why", Match: "m1", Seat: "A", EventID: 1}} {
		if r := c.Do(ctx, req); r.ExitCode() != wire.ExitNotYours {
			t.Fatal(r)
		}
	}
	for _, req := range []wire.Request{{V: 1, Cmd: "doctor"}, {V: 1, Cmd: "rule", Game: "DEMO", Ref: "1"}} {
		if r := c.Do(ctx, req); !r.OK {
			t.Fatal(r)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
