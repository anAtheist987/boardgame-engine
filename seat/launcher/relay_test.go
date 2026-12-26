package launcher

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/kernel/wire"
)

func binding(role Role) Binding {
	return Binding{Match: "m1", Seat: "A", Role: role, Revoked: make(chan struct{}), Expires: time.Now().Add(time.Minute)}
}

func view(b Binding) wire.Request {
	return wire.Request{V: 1, Cmd: "view", Match: b.Match, Seat: b.Seat}
}

func projected(rev int64) wire.Response {
	r := wire.Failure("INTERNAL")
	r.OK, r.Reject, r.Rev = true, nil, rev
	r.Data = wire.ViewData{View: wire.View{
		Entities: []wire.Entity{}, Zones: []wire.Zone{}, Tracks: []wire.Track{}, Prompts: []wire.Prompt{}, Panels: []wire.Panel{},
	}, Controls: []wire.Control{}, Privacy: "uncertified"}
	return r
}

func dial(t *testing.T, ctx context.Context, s *Session) *transport.Client {
	t.Helper()
	c, err := transport.Dial(ctx, s.Endpoint())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func retired(t *testing.T, s *Session, want error) {
	t.Helper()
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("session did not retire")
	}
	if s.Wait() != want || s.Close() != want {
		t.Fatal("unexpected session result")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if c, err := transport.Dial(ctx, s.Endpoint()); err == nil {
		c.Close()
		t.Fatal("retired address still live")
	}
}

func TestRoleAndSeatBoundary(t *testing.T) {
	const (
		all     = "principal delegate observer referee"
		players = "principal delegate"
	)
	const packet = `{"v":1,"match":"m1","seat":"A",`
	const id = `"commandId":"demo_finish_0001",`
	const finish = `"action":{"kind":"finish","path":[{"name":"kind","ids":["finish"]}]}`
	const amend = `"action":{"kind":"amend","path":[{"name":"kind","ids":["amend"]},{"name":"reason","ids":["correction"]},{"name":"patch","ids":["update"]}]}`
	cases := []struct {
		raw, roles string
	}{
		{packet + `"cmd":"view"}`, all},
		{packet + `"cmd":"log"}`, all},
		{packet + `"cmd":"wait","timeout":1}`, all},
		{packet + `"cmd":"why","eventId":1}`, all},
		{`{"v":1,"cmd":"doctor"}`, all},
		{`{"v":1,"cmd":"rule","game":"DEMO","ref":"DEMO:rules#1"}`, all},
		{`{"v":1,"cmd":"view","match":"m2","seat":"A"}`, ""},
		{`{"v":1,"cmd":"view","match":"m1","seat":"a"}`, ""},
		{`{"v":1,"cmd":"table","match":"m1","seat":"B","op":"status"}`, ""},
		{packet + id + `"cmd":"new","game":"DEMO","config":{"scenario":"single","seats":["A"],"variants":{}}}`, "principal"},
		{packet + `"cmd":"expand","basis":"p1@1"}`, players},
		{packet + `"cmd":"preview","basis":"p1@1",` + finish + `}`, players},
		{packet + id + `"cmd":"commit","basis":"p1@1",` + finish + `}`, players},
		{packet + id + `"cmd":"draft","basis":"p1@1","action":{"kind":"draft.seal","path":[{"name":"kind","ids":["draft.seal"]}]}}`, players},
		{packet + id + `"cmd":"undo","basis":"ctl.undo@3","to":1}`, players},
		{packet + `"cmd":"expand","basis":"ctl.amend@1"}`, "referee"},
		{packet + `"cmd":"expand","basis":"ctl.amend@1","path":[{"name":"kind","ids":["amend"]}]}`, "referee"},
		{packet + `"cmd":"expand","basis":"p1@1","path":[{"name":"kind","ids":["amend"]}]}`, ""},
		{packet + `"cmd":"preview","basis":"ctl.amend@1",` + amend + `}`, "referee"},
		{packet + id + `"cmd":"commit","basis":"ctl.amend@1",` + amend + `}`, "referee"},
		{packet + id + `"cmd":"commit","basis":"p1@1",` + amend + `}`, ""},
		{packet + id + `"cmd":"commit","basis":"ctl.amend@1",` + finish + `}`, ""},
		{packet + `"cmd":"table","op":"status"}`, players},
		{packet + `"cmd":"table","op":"inbox","channel":"staff","after":0}`, players},
		{packet + id + `"cmd":"table","op":"activity","input":"key"}`, "principal"},
		{packet + id + `"cmd":"table","op":"revoke"}`, "principal"},
		{packet + id + `"cmd":"table","op":"configure","policy":{}}`, "principal"},
		{packet + id + `"cmd":"table","op":"send","channel":"staff","window":"w","text":"private"}`, ""},
	}
	for _, role := range []Role{Principal, Delegate, Observer, Referee} {
		t.Run(string(role), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			b := binding(role)
			b.Create = role == Principal
			var calls atomic.Int32
			s, err := StartRelay(ctx, b, func(context.Context, wire.Request) wire.Response {
				calls.Add(1)
				return wire.Failure("UNSUPPORTED")
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			c := dial(t, ctx, s)
			for i, tc := range cases {
				req, err := wire.DecodeRequest([]byte(tc.raw))
				if err != nil {
					t.Fatalf("fixture %d: %v", i, err)
				}
				before := calls.Load()
				got := c.Call(ctx, req)
				want := wire.Failure("NOT_YOURS")
				if slices.Contains(strings.Fields(tc.roles), string(role)) {
					want = wire.Failure("UNSUPPORTED")
					before++
				}
				if !reflect.DeepEqual(got, want) || calls.Load() != before {
					t.Errorf("case %d %s %s: unexpected reply or upstream count, exit %d", i, req.Cmd, req.Op, got.ExitCode())
				}
			}
		})
	}
}

func TestBindingRequired(t *testing.T) {
	h := func(context.Context, wire.Request) wire.Response { return projected(1) }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := binding(Principal)
	if _, err := StartRelay(ctx, b, nil); err != ErrBinding {
		t.Fatal("nil upstream")
	}
	closed := make(chan struct{})
	close(closed)
	for _, mutate := range []func(*Binding){
		func(b *Binding) { b.Match = "" },
		func(b *Binding) { b.Seat = "A/B" },
		func(b *Binding) { b.Role = "operator" },
		func(b *Binding) { b.Role = Delegate; b.Create = true },
		func(b *Binding) { b.Revoked = closed },
		func(b *Binding) { b.Revoked = nil },
		func(b *Binding) { b.Expires = time.Now() },
	} {
		bad := b
		mutate(&bad)
		if _, err := StartRelay(ctx, bad, h); err != ErrBinding {
			t.Fatal("accepted invalid binding")
		}
	}
	s, err := StartRelay(ctx, b, h)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := dial(t, ctx, s)
	req := view(b)
	req.Cmd, req.Game, req.CommandID = "new", "DEMO", "demo_create_0001"
	req.Config = &wire.Config{Scenario: "single", Seats: []string{"A"}, Variants: wire.Fields{}}
	if c.Call(ctx, req).ExitCode() != wire.ExitNotYours {
		t.Fatal("principal lacked creation right")
	}
	cancel()
	retired(t, s, nil)
	if _, err := StartRelay(ctx, b, h); err != ErrBinding {
		t.Fatal("accepted canceled context")
	}
}

func TestSeparateSeatsAndRevokedWait(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, b := binding(Delegate), binding(Delegate)
	b.Seat = "B"
	revoke := make(chan struct{})
	a.Revoked = revoke
	entered := make(chan struct{})
	left := make(chan struct{})
	sa, err := StartRelay(ctx, a, func(ctx context.Context, r wire.Request) wire.Response {
		if r.Cmd == "wait" {
			close(entered)
			<-ctx.Done()
			close(left)
		}
		return projected(7)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sa.Close()
	sb, err := StartRelay(ctx, b, func(context.Context, wire.Request) wire.Response { return projected(9) })
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()
	if sa.Endpoint() == sb.Endpoint() {
		t.Fatal("shared address")
	}
	ca, cb := dial(t, ctx, sa), dial(t, ctx, sb)
	idle := dial(t, ctx, sa)
	if ca.Call(ctx, view(a)).Rev != 7 || cb.Call(ctx, view(b)).Rev != 9 ||
		ca.Call(ctx, view(b)).ExitCode() != 4 || cb.Call(ctx, view(a)).ExitCode() != 4 {
		t.Fatal("projection crossed seats")
	}
	result := make(chan wire.Response, 1)
	go func() {
		r := view(a)
		r.Cmd, r.Timeout = "wait", 60000
		result <- ca.Call(ctx, r)
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("wait was never admitted")
	}
	close(revoke)
	retired(t, sa, nil)
	select {
	case <-left:
	default:
		t.Fatal("handler survived revocation")
	}
	if r := <-result; r.OK || r.Rev != 0 {
		t.Fatal("late projection")
	}
	if idle.Call(ctx, view(a)).OK || cb.Call(ctx, view(b)).Rev != 9 {
		t.Fatal("wrong relay retired")
	}
}

func TestGrantExpiry(t *testing.T) {
	b := binding(Delegate)
	b.Expires = time.Now().Add(250 * time.Millisecond)
	s, err := StartRelay(context.Background(), b, func(context.Context, wire.Request) wire.Response { return projected(1) })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	retired(t, s, nil)
	if time.Now().Before(b.Expires) {
		t.Fatal("premature expiry")
	}
}

func TestRevokedWriteDoesNotRetryOrExposeAck(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b := binding(Principal)
	revoke := make(chan struct{})
	b.Revoked = revoke
	var calls atomic.Int32
	s, err := StartRelay(ctx, b, func(call context.Context, r wire.Request) wire.Response {
		if calls.Add(1) == 1 {
			close(revoke)
		}
		<-call.Done()
		// Even a valid late acknowledgment must stay off the retired stream.
		resp := projected(42)
		resp.Data = wire.ActivityData{LeaseMs: 15000, Ack: wire.Ack{CommandID: r.CommandID}}
		return resp
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := dial(t, ctx, s)
	r := view(b)
	r.Cmd, r.Op, r.Input, r.CommandID = "table", "activity", "speech", "demo_speech_0001"
	if got := c.Call(ctx, r); !reflect.DeepEqual(got, wire.Failure("OUTCOME_UNKNOWN")) {
		t.Fatal("lost write must return a safe uncertain outcome")
	}
	retired(t, s, nil)
	if c.Call(ctx, r).OK || calls.Load() != 1 {
		t.Fatal("retired stream retried the write")
	}
}
