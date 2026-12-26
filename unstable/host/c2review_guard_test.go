//go:build bge_test && c2review

package host

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/seat/launcher"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
)

// Only A has a decision. Trying the issued basis in B's own namespace
// must be indistinguishable from inventing an absent prompt.
func TestC2PromptIsolation(t *testing.T) {
	s := sampleServer(t, sampleSetup(t, &sampleProvider{}, false), &sampleProvider{})
	a := principal(t, s)
	view := wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"}
	prompts := phaseOK(t, s.Handler(a), view).Data.(wire.ViewData).View.Prompts
	if len(prompts) != 1 || prompts[0].ID != "p1" || prompts[0].Ver != 1 {
		t.Fatal("missing real prompt")
	}
	b, code := s.Grant(table.Binding{Match: "m1", Seat: "B", Role: table.Principal}, time.Minute)
	if code != "" {
		t.Fatal(code)
	}
	cfg := phaseTable("configure", "review_enable_001")
	pol := phasePolicy()
	cfg.Seat, cfg.Policy = "B", &pol
	phaseOK(t, s.Handler(b), cfg)
	g, code := s.Advise(b, time.Minute)
	if code != "" {
		t.Fatal(code)
	}
	read := s.Handler(g)
	view.Seat = "B"
	if len(phaseOK(t, read, view).Data.(wire.ViewData).View.Prompts) != 0 {
		t.Fatal("unexpected prompt for B")
	}
	for _, seat := range []string{"A", "B", "absent"} {
		for _, basis := range []string{"p1@1", "p999@1"} {
			q := wire.Request{V: 1, Cmd: "expand", Match: "m1", Seat: seat, Basis: basis, Path: wire.Path{}}
			phaseDenied(t, read(t.Context(), q), "NOT_YOURS")
			q.Cmd, q.Path = "preview", nil
			q.Action = &wire.Action{Kind: "roll", Path: wire.Path{{Name: "kind", IDs: []string{"roll"}}}}
			phaseDenied(t, read(t.Context(), q), "NOT_YOURS")
		}
	}
}

func TestC2ReadExpiry(t *testing.T) {
	now := time.Unix(100, 0)
	armed := false
	f := newPhaseFixture(t, phasePolicy(), phaseOptions{
		now: func() time.Time { return now },
		after: func(q wire.Request, out exec.Outcome) {
			if armed && q.Cmd == "view" && out.Result.OK {
				armed = false
				now = now.Add(time.Minute)
			}
		},
	})
	_, g, _ := bindApproval(t, f)
	armed = true
	q := wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"}
	phaseDenied(t, f.server.Handler(g)(t.Context(), q), "NOT_YOURS")
	if armed {
		t.Fatal("missed delivery boundary")
	}
}

// The trusted API can mint two separate seals from one activity. A failed
// packet comparison must burn that activity, even for a sibling connection.
func TestC2GapKey(t *testing.T) {
	for _, field := range []string{"action", "basis", "match", "seat", "command", "proposal", "cancel", "collision", "checked"} {
		t.Run(field, func(t *testing.T) {
			f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
			s := f.server
			p, g, d := bindApproval(t, f)
			s.SetCopilotWrites(true)
			sibling, code := s.Advise(p, time.Minute)
			if code != "" {
				t.Fatal(code)
			}
			phaseOK(t, s.Handler(sibling), wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"})
			key := phaseTable("activity", "second_review_key_01")
			key.Input = "key"
			phaseOK(t, s.Handler(p), key)
			d.Key = key.CommandID
			q := f.finish
			if field == "collision" {
				q.CommandID = newRequest().CommandID
			}
			if field == "checked" {
				d.Preview = "changed"
			}
			a := Approve(p, g, d, q)
			if a == nil {
				t.Fatal("missing original approval")
			}
			request, id, ctx := q, d.Proposal, t.Context()
			switch field {
			case "action":
				request.Action = &wire.Action{Kind: "other", Path: wire.Path{{Name: "kind", IDs: []string{"other"}}}}
			case "basis":
				request.Basis = "p1@2"
			case "match":
				request.Match = "m2"
			case "seat":
				request.Seat = "B"
			case "command":
				request.CommandID = "review_command_001"
			case "proposal":
				id = "previous"
			case "cancel":
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			}
			out, reason := s.Submit(ctx, p, a, id, request)
			if out.OK || out.Receipt != nil || out.Replayed || out.Reject == nil {
				t.Fatal("substituted packet admitted")
			}
			switch field {
			case "collision":
				phaseDenied(t, out, "ID_REUSE")
			case "checked":
				if reason != "PREVIEW_CHANGED" {
					t.Fatal("missed checked rejection")
				}
			case "cancel":
				phaseDenied(t, out, "INTERNAL")
			default:
				if reason != "ACTION_CHANGED" {
					t.Fatal("missed packet comparison")
				}
			}
			// No ID reservation, even for the original bytes. Do not submit the
			// spent seal again first: its second call would consume the table key.
			if _, found, err := s.slot("m1").log.Lookup(f.finish); err != nil || found {
				t.Fatal("reserved ID")
			}
			fresh := f.finish
			fresh.CommandID = "replacement_command_01"
			d.Proposal = "another"
			d.Preview, _ = wire.Digest(wire.PreviewData{Events: []wire.VisibleEvent{phaseEnded()}})
			again := Approve(p, sibling, d, fresh)
			if again == nil {
				return
			}
			retry, _ := s.Submit(t.Context(), p, again, d.Proposal, fresh)
			if retry.OK {
				phaseWritten(t, fresh, retry)
				f.durable(t, 1)
				t.Fatal("same key authorized a different proposal and command on sibling after rejection")
			}
			f.durable(t, 0)
		})
	}
}

// Deliberate provider regression: the visible revision and the full preview
// survive, but the seat projection acquired a track after the last read.
type c2ChangedView struct {
	exec.Engine
	seen bool
}

func (e *c2ChangedView) Prepare(q wire.Request, check func(wire.PreviewData) string) exec.Outcome {
	out := e.Engine.Prepare(q, check)
	if q.Cmd == "view" && out.Result.OK {
		d := out.Result.Data.(wire.ViewData)
		d.View.Tracks = append(d.View.Tracks, wire.Track{ID: "change", Value: 1, Max: 2})
		out.Result.Data = d
		e.seen = true
	}
	return out
}

func TestC2GapView(t *testing.T) {
	f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
	s := f.server
	s.SetCopilotWrites(true)
	p, g, d := bindApproval(t, f)
	a := Approve(p, g, d, f.finish)
	m := s.slot("m1")
	probe := &c2ChangedView{Engine: m.engine}
	m.engine = probe
	out, _ := s.Submit(t.Context(), p, a, d.Proposal, f.finish)
	if !probe.seen {
		t.Fatal("missed locked view")
	}
	if out.OK {
		phaseWritten(t, f.finish, out)
		t.Fatal("changed projection accepted at unchanged revision")
	}
	f.durable(t, 0)
}

func TestC2Authority(t *testing.T) {
	for _, mode := range []string{"after-save", "lease", "grant", "switch", "cancel", "owner", "policy", "takeover", "advice", "player"} {
		t.Run(mode, func(t *testing.T) {
			now := time.Unix(100, 0)
			var s *Server
			var reached bool
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f := newPhaseFixture(t, phasePolicy(), phaseOptions{now: func() time.Time { return now }, after: func(q wire.Request, o exec.Outcome) {
				if q.Cmd != "commit" || !o.Durable {
					return
				}
				reached = true
				switch mode {
				case "lease":
					now = now.Add(15 * time.Second)
				case "grant":
					now = now.Add(time.Minute)
				case "switch":
					s.SetCopilotWrites(false)
				case "cancel":
					cancel()
				}
			}})
			s = f.server
			if s.CopilotWrites() {
				t.Fatal("writes enabled")
			}
			s.SetCopilotWrites(true)
			p, g, d := bindApproval(t, f)
			a := Approve(p, g, d, f.finish)
			sender := p
			switch mode {
			case "after-save":
				reads := 0
				a.seal.now = func() time.Time {
					reads++
					if reads == 1 {
						return d.Expires.Add(-time.Millisecond)
					}
					if _, q, err := s.slot("m1").confirmationSlot("A"); err == nil && q != nil {
						reached = true
					}
					return d.Expires
				}
			case "owner":
				s.Revoke(p)
			case "takeover":
				q := phaseTable("activity", "takeover_speech_01")
				q.Input = "speech"
				phaseOK(t, f.owner, q)
			case "policy":
				q := phaseTable("configure", "same_policy_again")
				pol := phasePolicy()
				q.Policy = &pol
				phaseOK(t, f.owner, q)
			case "advice":
				sender = g
			case "player":
				if Approve(f.grant, g, d, f.finish) != nil {
					t.Fatal("playing approval")
				}
				sender = f.grant
			}
			out, reason := s.Submit(ctx, sender, a, d.Proposal, f.finish)
			if out.OK || out.Receipt != nil || out.Replayed || out.Reject == nil {
				t.Fatal("authority loss admitted")
			}
			switch mode {
			case "after-save", "lease", "grant", "switch", "cancel":
				if !reached {
					t.Fatal("missed injected boundary")
				}
				if mode == "after-save" && reason != "EXPIRED" {
					t.Fatal(reason)
				}
			default:
				if paths, err := filepath.Glob(filepath.Join(s.slot("m1").dir, "confirmation-*")); err != nil || len(paths) != 0 {
					t.Fatal("saved before authority check")
				}
			}
			f.durable(t, 0)
		})
	}
}

func TestC2Quota(t *testing.T) {
	now := time.Unix(100, 0)
	f := newPhaseFixture(t, phasePolicy(), phaseOptions{now: func() time.Time { return now }})
	s := f.server
	if code := s.Channels("m1", []wire.Channel{{ID: "room", Kind: "public", Window: "w1", Members: []string{"A"}}}); code != "" {
		t.Fatal(code)
	}
	p := principal(t, s)
	g, code := s.Advise(p, time.Minute)
	if code != "" {
		t.Fatal(code)
	}
	h := s.Handler(g)
	view := wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"}
	phaseOK(t, h, view)
	send := phaseTable("send", "review_quota_001")
	send.Channel, send.Window, send.Text = "room", "w1", "once"
	key := phaseTable("activity", "review_activity_01")
	key.Input = "key"
	for _, q := range []wire.Request{key, send, f.finish} {
		phaseDenied(t, h(t.Context(), q), "NOT_YOURS")
	}
	b := f.grant.Binding()
	b.TrustedSend = true
	player, code := s.Grant(b, time.Minute)
	if code != "" {
		t.Fatal(code)
	}
	play := s.Handler(player)
	phaseOK(t, play, view)
	phaseOK(t, play, send)
	phaseDenied(t, h(t.Context(), send), "NOT_YOURS")
	if retry := play(t.Context(), send); !retry.OK || !retry.Replayed {
		t.Fatal("send retry")
	}
	send.CommandID = "review_quota_002"
	phaseDenied(t, play(t.Context(), send), "ORDER_BLOCKED")
	inbox := phaseTable("inbox", "")
	inbox.Channel = "room"
	inbox.After = new(int64)
	if len(phaseOK(t, f.owner, inbox).Data.(wire.InboxData).Messages) != 1 {
		t.Fatal("resent")
	}
	phaseOK(t, s.Handler(p), key)
	now = now.Add(10 * time.Second)
	phaseDenied(t, h(t.Context(), key), "NOT_YOURS")
	if retry := s.Handler(p)(t.Context(), key); !retry.OK || !retry.Replayed {
		t.Fatal("key retry")
	}
	if phaseOK(t, f.owner, phaseTable("status", "")).Data.(wire.StatusData).LeaseMs != 5000 {
		t.Fatal("renewed")
	}
	phaseOK(t, h, view)
	phaseDenied(t, play(t.Context(), view), "NOT_YOURS")
}

func TestC2Retire(t *testing.T) {
	f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
	s := f.server
	p, g, _ := bindApproval(t, f)
	in := make(chan struct{})
	relay, err := launcher.StartRelay(t.Context(), launcher.ForGrant(g), func(ctx context.Context, q wire.Request) wire.Response {
		r := s.Handler(g)(ctx, q)
		close(in)
		<-ctx.Done()
		return r
	})
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	c, err := transport.Dial(t.Context(), relay.Endpoint())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	result := make(chan wire.Response, 1)
	go func() { result <- c.Call(t.Context(), wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"}) }()
	select {
	case <-in:
	case <-time.After(5 * time.Second):
		t.Fatal("no request")
	}
	s.Revoke(p)
	select {
	case <-relay.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("not retired")
	}
	if r := <-result; r.OK || r.Data != nil {
		t.Fatal("returned retired view")
	}
	if next, err := transport.Dial(t.Context(), relay.Endpoint()); err == nil {
		next.Close()
		t.Fatal("dial after retirement")
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(filepath.Dir(relay.Endpoint())); !os.IsNotExist(err) {
			t.Fatal("socket directory survived")
		}
	}
}
