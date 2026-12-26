package host

import (
	"os"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/unstable/host/tablestore"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

// Ordinary v1 requests only. DESIGN §§3.6, 6, 10 supply the expected
// transcript and authority rules. No phase driver or proof callback.
type phaseFixture struct {
	dir      string
	server   *Server
	owner    transport.Handler
	delegate transport.Handler
	grant    *table.Grant
	finish   wire.Request
	catalog  table.Catalog
}

type phaseOptions struct {
	now     func() time.Time
	catalog table.Catalog
	after   func(wire.Request, exec.Outcome)
}

// Observe a real DEMO preparation without changing its result or publication.
type observedDemo struct {
	exec.Engine
	after func(wire.Request, exec.Outcome)
}

func (e observedDemo) Prepare(r wire.Request, confirm func(wire.PreviewData) string) exec.Outcome {
	out := e.Engine.Prepare(r, confirm)
	e.after(r, out)
	return out
}

func openPhaseHost(t *testing.T, dir string, opts phaseOptions) *Server {
	t.Helper()
	s := openServer(t, dir)
	f := demo.Factory()
	if opts.after != nil {
		open := f.Open
		f.Open = func(id string, c wire.Config, seed [32]byte) (exec.Engine, error) {
			e, err := open(id, c, seed)
			if err != nil {
				return nil, err
			}
			return observedDemo{e, opts.after}, nil
		}
	}
	if s.Register(f) != nil {
		t.Fatal("DEMO registration failed")
	}
	if opts.now != nil || opts.catalog != nil {
		// H has no operator clock or catalog option. Only these fixtures
		// initialize the real A service before the first operator grant.
		m := s.slot("m1")
		m.mu.Lock()
		defer m.mu.Unlock()
		if os.MkdirAll(m.dir, 0700) != nil {
			t.Fatal("match directory unavailable")
		}
		store, err := tablestore.Open(m.dir)
		if err != nil {
			t.Fatal("table store unavailable")
		}
		m.table, err = table.Open(table.Config{Match: "m1", Store: store, Now: opts.now, Catalog: opts.catalog})
		if err != nil {
			t.Fatal("table initialization failed")
		}
	}
	return s
}

func phasePolicy() wire.Policy {
	return wire.Policy{Level: "L0", Overrides: map[string]string{}, Enabled: true, Orders: []wire.Order{}}
}

func phaseTable(op, id string) wire.Request {
	return wire.Request{V: 1, Cmd: "table", Match: "m1", Seat: "A", Op: op, CommandID: id}
}

func phaseOK(t *testing.T, h transport.Handler, r wire.Request) wire.Response {
	t.Helper()
	got := h(t.Context(), r)
	if !got.OK || got.Replayed || !transport.Matches(r, got) {
		t.Fatalf("%s %s expected fresh success, exit %d", r.Cmd, r.Op, got.ExitCode())
	}
	return got
}

func phaseDenied(t *testing.T, got wire.Response, code string) {
	t.Helper()
	if got.OK || got.Replayed || got.Data != nil || got.Receipt != nil || got.Reject == nil ||
		got.Reject.Code != code || !slices.Equal(got.Reject.RuleRef, wire.Failure(code).Reject.RuleRef) {
		t.Fatalf("expected unreplayed %s denial, exit %d", code, got.ExitCode())
	}
	if code == "NOT_YOURS" && !reflect.DeepEqual(got, wire.Failure(code)) {
		t.Fatal("authority denial disclosed position or guidance")
	}
}

func phaseEnded() wire.VisibleEvent {
	return wire.VisibleEvent{Kind: "ended", Source: "engine", RuleRef: wire.Refs{"DEMO:rules#1"}, Fields: wire.Fields{}}
}

func newPhaseFixture(t *testing.T, policy wire.Policy, opts phaseOptions) *phaseFixture {
	t.Helper()
	f := &phaseFixture{dir: t.TempDir(), catalog: opts.catalog}
	f.server = openPhaseHost(t, f.dir, opts)
	f.owner = f.server.Handler(principal(t, f.server))
	create := newRequest()
	create.Game = "DEMO"
	phaseOK(t, f.owner, create)
	config := phaseTable("configure", "phase_config_0001")
	config.Policy = &policy
	phaseOK(t, f.owner, config)
	g, code := f.server.Grant(table.Binding{Match: "m1", Seat: "A", Role: table.Delegate}, time.Minute)
	if code != "" || g == nil {
		t.Fatal("delegate grant failed", code)
	}
	f.grant, f.delegate = g, f.server.Handler(g)
	view := phaseOK(t, f.delegate, wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"})
	data := view.Data.(wire.ViewData)
	if view.Rev != 1 || data.Privacy != "certified" || !slices.Equal(view.Now.Where, []string{"play"}) ||
		len(data.View.Prompts) != 1 || data.View.Prompts[0].Seat != "A" ||
		data.View.Prompts[0].ID != "p1" || data.View.Prompts[0].Ver != 1 {
		t.Fatal("expected certified DEMO opening")
	}
	f.finish = wire.Request{V: 1, Cmd: "commit", Match: "m1", Seat: "A", Basis: "p1@1", CommandID: "phase_finish_0001",
		Action: &wire.Action{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}}}
	preview := f.finish
	preview.Cmd, preview.CommandID = "preview", ""
	got := phaseOK(t, f.delegate, preview)
	if got.Rev != 1 || !reflect.DeepEqual(got.Data, wire.PreviewData{Events: []wire.VisibleEvent{phaseEnded()}}) {
		t.Fatal("expected reversible DEMO preview without a stop")
	}
	status := phaseOK(t, f.delegate, phaseTable("status", "")).Data.(wire.StatusData)
	if !status.Delegated || status.LeaseMs != 0 || !reflect.DeepEqual(status.Policy, policy) {
		t.Fatal("unexpected authority after preview")
	}
	return f
}

func phaseWritten(t *testing.T, r wire.Request, got wire.Response) {
	t.Helper()
	if !got.OK || got.Replayed || !transport.Matches(r, got) || got.Rev != 2 || got.Receipt.Events != [2]int64{2, 2} ||
		!slices.Equal(got.Now.Where, []string{"terminal"}) || !reflect.DeepEqual(got.Data.(wire.WriteData).Events[0].Event, phaseEnded()) {
		t.Fatal("expected one fresh terminal receipt")
	}
}

// Every DEMO success is visible to A. Recover from disk with a new principal
// and the original factory, then count effects independently of any replies.
func (f *phaseFixture) durable(t *testing.T, finishes int) {
	t.Helper()
	if f.server.Close() != nil {
		t.Fatal("close before recovery failed")
	}
	s := openPhaseHost(t, f.dir, phaseOptions{catalog: f.catalog})
	h := s.Handler(principal(t, s))
	log := phaseOK(t, h, wire.Request{V: 1, Cmd: "log", Match: "m1", Seat: "A"})
	page := log.Data.(wire.LogData)
	want := int64(1 + finishes)
	if log.Rev != want || page.After != want || len(page.Events) != int(want) ||
		page.Events[0].EventID != 1 || page.Events[0].Rev != 1 || page.Events[0].Event.Kind != "created" {
		t.Fatalf("unexpected recovered log, want %d finish effects", finishes)
	}
	where := "play"
	if finishes == 1 {
		where = "terminal"
		if !reflect.DeepEqual(page.Events[1], wire.StreamEvent{EventID: 2, Rev: 2, Event: phaseEnded()}) {
			t.Fatal("unexpected recovered terminal event")
		}
	}
	view := phaseOK(t, h, wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"})
	if view.Rev != want || len(view.Data.(wire.ViewData).View.Prompts) != 1-finishes ||
		!slices.Equal(view.Now.Where, []string{where}) {
		t.Fatal("recovered position disagrees with log")
	}
}

func TestPhaseGuardAdmitAndRetry(t *testing.T) {
	f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
	first := f.delegate(t.Context(), f.finish)
	phaseWritten(t, f.finish, first)
	retry := f.delegate(t.Context(), f.finish)
	first.Replayed = true
	if !reflect.DeepEqual(first, retry) {
		t.Fatal("identical retry changed the original result")
	}
	f.durable(t, 1)
}

func TestPhaseGuardBinding(t *testing.T) {
	for _, change := range []string{"seat", "match", "operator-revoke", "principal-revoke", "replace-policy"} {
		t.Run(change, func(t *testing.T) {
			f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
			r := f.finish
			switch change {
			case "seat":
				r.Seat = "B"
			case "match":
				r.Match = "m2"
			case "operator-revoke":
				f.server.Revoke(f.grant)
			case "principal-revoke":
				phaseOK(t, f.owner, phaseTable("revoke", "phase_revoke_0001"))
				if g, code := f.server.Grant(f.grant.Binding(), time.Minute); g != nil || code != "NOT_YOURS" {
					t.Fatal("delegation survived principal revoke")
				}
			case "replace-policy":
				// Even an identical enabled policy is a new authorization epoch.
				p := phasePolicy()
				req := phaseTable("configure", "phase_config_0002")
				req.Policy = &p
				phaseOK(t, f.owner, req)
				g, code := f.server.Grant(f.grant.Binding(), time.Minute)
				if g == nil || code != "" {
					t.Fatal("replacement grant failed")
				}
				phaseDenied(t, f.server.Handler(g)(t.Context(), r), "CONFIRM_REQUIRED")
			}
			phaseDenied(t, f.delegate(t.Context(), r), "NOT_YOURS")
			f.durable(t, 0)
		})
	}
}

func TestPhaseGuardBasis(t *testing.T) {
	for _, winner := range []string{"principal", "delegate"} {
		t.Run(winner, func(t *testing.T) {
			f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
			owner := f.finish
			owner.CommandID = "principal_finish_01"
			first, second, a, b := f.owner, f.delegate, owner, f.finish
			if winner == "delegate" {
				first, second, a, b = second, first, b, a
			}
			phaseWritten(t, a, first(t.Context(), a))
			stale := second(t.Context(), b)
			phaseDenied(t, stale, "STALE_BASIS")
			if stale.Rev != 2 {
				t.Fatal("stale result missed the winning revision")
			}
			f.durable(t, 1)
		})
	}
}

func TestPhaseGuardTakeover(t *testing.T) {
	for _, winner := range []string{"activity", "commit"} {
		t.Run(winner, func(t *testing.T) {
			// Pause the actual locked view used to answer activity, or the
			// successful commit preparation just before H's last admission.
			entered, release := make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			var pause string
			f := newPhaseFixture(t, phasePolicy(), phaseOptions{after: func(r wire.Request, out exec.Outcome) {
				if r.Cmd == pause && out.Result.OK {
					pause = ""
					close(entered)
					<-release
				}
			}})
			defer resume()
			activity := phaseTable("activity", "phase_activity_01")
			activity.Input = "speech"
			start := func(h transport.Handler, r wire.Request) <-chan wire.Response {
				ready := make(chan struct{})
				result := make(chan wire.Response, 1)
				go func() {
					close(ready)
					result <- h(t.Context(), r)
				}()
				<-ready
				return result
			}
			pause = "view"
			first, second, a, b := f.owner, f.delegate, activity, f.finish
			if winner == "commit" {
				pause = "commit"
				first, second, a, b = second, first, b, a
			}
			one := start(first, a)
			select {
			case <-entered:
			case <-one:
				t.Fatal("first request missed the preparation barrier")
			}
			m := f.server.slot("m1")
			if m.mu.TryLock() {
				m.mu.Unlock()
				t.Fatal("preparation outside match lock")
			}
			two := start(second, b)
			select {
			case <-two:
				t.Fatal("second request crossed the locked preparation")
			default:
			}
			resume()
			takeover, write := <-one, <-two
			effects := 0
			if winner == "commit" {
				takeover, write = write, takeover
				phaseWritten(t, f.finish, write)
				effects = 1
			} else {
				phaseDenied(t, write, "NOT_YOURS")
			}
			if !takeover.OK || takeover.Replayed || !transport.Matches(activity, takeover) ||
				takeover.Rev != int64(1+effects) || takeover.Data.(wire.ActivityData).LeaseMs != 15000 {
				t.Fatal("activity did not acknowledge the expected position and lease")
			}
			// A retired grant cannot retrieve a winning receipt either.
			phaseDenied(t, f.delegate(t.Context(), f.finish), "NOT_YOURS")
			status := phaseOK(t, f.owner, phaseTable("status", "")).Data.(wire.StatusData)
			if status.Delegated || status.LeaseMs == 0 {
				t.Fatal("principal activity did not retire the delegate and hold the lease")
			}
			if g, code := f.server.Grant(f.grant.Binding(), time.Minute); g != nil || code != "LEASE_HELD" {
				t.Fatal("fresh delegation during lease")
			}
			f.durable(t, effects)
		})
	}
}

func TestPhaseGuardLease(t *testing.T) {
	now := time.Unix(100, 0)
	f := newPhaseFixture(t, phasePolicy(), phaseOptions{now: func() time.Time { return now }})
	activity := phaseTable("activity", "phase_activity_01")
	activity.Input = "touch"
	phaseOK(t, f.owner, activity)
	now = now.Add(15*time.Second - time.Nanosecond)
	phaseDenied(t, f.delegate(t.Context(), f.finish), "NOT_YOURS")
	if g, code := f.server.Grant(f.grant.Binding(), time.Minute); g != nil || code != "LEASE_HELD" {
		t.Fatal("lease ended early")
	}
	now = now.Add(time.Nanosecond)
	g, code := f.server.Grant(f.grant.Binding(), time.Minute)
	if code != "" || g == nil {
		t.Fatal("fresh delegation denied after lease")
	}
	phaseDenied(t, f.delegate(t.Context(), f.finish), "NOT_YOURS")
	phaseDenied(t, f.server.Handler(g)(t.Context(), f.finish), "CONFIRM_REQUIRED")
	f.durable(t, 0)
}

func TestPhaseGuardExpiry(t *testing.T) {
	for _, when := range []string{"before-submit", "after-prepare"} {
		t.Run(when, func(t *testing.T) {
			now := time.Unix(100, 0)
			opts := phaseOptions{now: func() time.Time { return now }}
			var expiry time.Time
			prepared := false
			if when == "after-prepare" {
				opts.after = func(r wire.Request, out exec.Outcome) {
					if r.Cmd == "commit" && out.Result.OK && out.Durable {
						prepared = true
						now = expiry
					}
				}
			}
			f := newPhaseFixture(t, phasePolicy(), opts)
			expiry = f.grant.Expires()
			if when == "before-submit" {
				now = expiry
			}
			phaseDenied(t, f.delegate(t.Context(), f.finish), "NOT_YOURS")
			if prepared != (when == "after-prepare") {
				t.Fatal("missed the intended expiry boundary")
			}
			f.durable(t, 0)
		})
	}
}

func TestPhaseGuardPolicy(t *testing.T) {
	for _, level := range []string{"L2", "play-override"} {
		t.Run(level, func(t *testing.T) {
			p := phasePolicy()
			if level == "L2" {
				p.Level = "L2"
			} else {
				p.Overrides["play"] = "L2"
			}
			f := newPhaseFixture(t, p, phaseOptions{})
			phaseDenied(t, f.delegate(t.Context(), f.finish), "CONFIRM_REQUIRED")
			f.durable(t, 0)
		})
	}

	order := wire.Order{Kind: "finish", Source: "slot", Field: "kind", Op: "eq", Value: "other"}
	t.Run("stock-no-catalog", func(t *testing.T) {
		f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
		p := phasePolicy()
		p.Orders = []wire.Order{order}
		config := phaseTable("configure", "phase_config_0002")
		config.Policy = &p
		phaseDenied(t, f.owner(t.Context(), config), "USAGE")
		status := phaseOK(t, f.delegate, phaseTable("status", "")).Data.(wire.StatusData)
		if !status.Delegated || !reflect.DeepEqual(status.Policy, phasePolicy()) {
			t.Fatal("unsupported order changed the existing authority")
		}
		f.durable(t, 0)
	})
	// Only the test catalog declares these fields. DEMO has no amount
	// on ended, so the corresponding event predicate must be unknown.
	catalog := table.Catalog{
		{Kind: "finish", Source: "slot", Field: "kind"}:    "string",
		{Kind: "finish", Source: "ended", Field: "amount"}: "int",
	}
	t.Run("catalog-false", func(t *testing.T) {
		p := phasePolicy()
		p.Orders = []wire.Order{order}
		f := newPhaseFixture(t, p, phaseOptions{catalog: catalog})
		phaseDenied(t, f.delegate(t.Context(), f.finish), "ORDER_BLOCKED")
		f.durable(t, 0)
	})
	t.Run("catalog-unknown", func(t *testing.T) {
		p := phasePolicy()
		p.Orders = []wire.Order{{Kind: "finish", Source: "ended", Field: "amount", Op: "le", Value: int64(1)}}
		f := newPhaseFixture(t, p, phaseOptions{catalog: catalog})
		phaseDenied(t, f.delegate(t.Context(), f.finish), "CONFIRM_REQUIRED")
		f.durable(t, 0)
	})
}
