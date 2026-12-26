package table_test

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/kernel/wire"
)

type storage struct {
	data  []byte
	syncs int
	fail  string
	gate  func()
}

var private = errors.New("private store canary")

func (s *storage) Load() ([]byte, error) {
	if s.fail == "load" {
		return nil, private
	}
	return bytes.Clone(s.data), nil
}

func (s *storage) SaveSync(p []byte) error {
	s.syncs++
	if s.gate != nil {
		s.gate()
	}
	if s.fail == "before" {
		return private
	}
	s.data = bytes.Clone(p)
	if s.fail == "after" {
		return private
	}
	return nil
}

type fixture struct {
	*table.Service
	clock time.Time
	store *storage
	p     *table.Grant
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{clock: time.Unix(1000, 0), store: new(storage)}
	f.open(t, false)
	return f
}

func (f *fixture) open(t *testing.T, uncertain bool) {
	t.Helper()
	s, err := table.Open(table.Config{Match: "m", Store: f.store, Now: func() time.Time { return f.clock },
		Catalog: catalog(), Uncertain: uncertain})
	if err != nil {
		t.Fatal(err)
	}
	f.Service = s
	f.p = f.grant(t, "A", table.Principal, false)
}

func (f *fixture) grant(t *testing.T, seat string, role table.Role, driver bool) *table.Grant {
	t.Helper()
	g, code := f.GrantLocked(table.Binding{Match: "m", Seat: seat, Role: role, TrustedSend: driver}, time.Hour)
	if code != "" || g == nil {
		t.Fatalf("grant %s: %q", role, code)
	}
	return g
}

func req(op string, id int) wire.Request {
	r := wire.Request{V: 1, Cmd: "table", Op: op, Match: "m", Seat: "A"}
	if id != 0 {
		r.CommandID = fmt.Sprintf("test_command_%06d", id)
	}
	if op == "activity" {
		r.Input = "speech"
	}
	return r
}

func (f *fixture) call(g *table.Grant, r wire.Request) wire.Response {
	return f.HandleLocked(g, r, wire.Response{Rev: 7, Now: wire.Now{Yours: []string{"p1"}}, Next: []string{"bge view -m m -s A"}})
}

func must(t *testing.T, r wire.Response) wire.Data {
	t.Helper()
	if !r.OK || r.Receipt != nil || r.ExitCode() != 0 {
		t.Fatalf("expected table success, got %+v, reject=%+v", r, r.Reject)
	}
	packet, err := wire.Canonical(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wire.DecodeResponse(packet); err != nil {
		t.Fatalf("wire round trip failed: %v", err)
	}
	return r.Data
}

func reject(t *testing.T, r wire.Response, code string) {
	t.Helper()
	if r.OK || r.Reject == nil || r.Reject.Code != code || r.ExitCode() != wire.ExitCode(code) || r.Replayed || r.Data != nil {
		t.Fatalf("want %s, got %+v, reject=%+v", code, r, r.Reject)
	}
	if code == "NOT_YOURS" {
		got, _ := wire.Canonical(r)
		want, _ := wire.Canonical(wire.Failure(code))
		if !bytes.Equal(got, want) {
			t.Fatalf("private denial: %s", got)
		}
	}
}

func status(t *testing.T, f *fixture, g *table.Grant) wire.StatusData {
	t.Helper()
	r := req("status", 0)
	r.Seat = g.Binding().Seat
	return must(t, f.call(g, r)).(wire.StatusData)
}

func config(n int, level string, orders ...wire.Order) wire.Request {
	r := req("configure", n)
	r.Policy = &wire.Policy{Enabled: true, Level: level, Orders: orders}
	return r
}

func (f *fixture) enable(t *testing.T, r wire.Request) *table.Grant {
	t.Helper()
	must(t, f.call(f.p, r))
	g := f.grant(t, "A", table.Delegate, false)
	f.ViewedLocked(g)
	return g
}

func move(kind string, steps ...wire.Step) wire.Request {
	return wire.Request{V: 1, Cmd: "commit", Match: "m", Seat: "A", CommandID: "write_command_01", Basis: "p@1",
		Action: &wire.Action{Kind: kind, Path: append(wire.Path{{Name: "kind", IDs: []string{kind}}}, steps...)}}
}

func decision(tags ...string) table.Decision {
	return table.Decision{Phase: "auction", Tags: tags, Preview: &wire.PreviewData{}}
}

func check(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func retired(t *testing.T, g *table.Grant, want bool) {
	t.Helper()
	select {
	case <-g.Done():
		if !want {
			t.Fatal("unexpected retirement")
		}
	default:
		if want {
			t.Fatal("missing retirement")
		}
	}
}

func TestFixedAuthority(t *testing.T) {
	f := setup(t)
	opts := table.Binding{Match: "m", Seat: "A", Role: table.Principal, Create: true}
	p, code := f.GrantLocked(opts, time.Minute)
	check(t, code, "")
	if p.Binding() != opts || !p.Expires().Equal(f.clock.Add(time.Minute)) {
		t.Fatal("binding changed")
	}
	opts.Seat = "B"
	v := wire.Request{V: 1, Cmd: "view", Match: "m", Seat: "A"}
	assert := func(g *table.Grant, r wire.Request, code string) { t.Helper(); check(t, f.AuthorizeLocked(g, r), code) }
	assert(p, v, "")
	copied := *p
	for _, g := range []*table.Grant{nil, {}, &copied, setup(t).p} {
		assert(g, v, "NOT_YOURS")
		f.RevokeLocked(g)
	}
	assert(p, v, "")
	for _, bad := range []table.Binding{
		{Match: "other", Seat: "A", Role: table.Principal},
		{Match: "m", Seat: "bad seat", Role: table.Principal},
		{Match: "m", Seat: "A", Role: "admin"},
		{Match: "m", Seat: "A", Role: table.Delegate, Create: true},
		{Match: "m", Seat: "A", Role: table.Delegate},
	} {
		g, c := f.GrantLocked(bad, time.Minute)
		check(t, c, "NOT_YOURS")
		if g != nil {
			t.Fatal("bad grant")
		}
	}
	_, code = f.GrantLocked(opts, 0)
	check(t, code, "NOT_YOURS")
	for _, r := range []wire.Request{
		{V: 1, Cmd: "view", Match: "m", Seat: "B"},
		{V: 1, Cmd: "wait", Match: "x", Seat: "A"},
		{V: 1, Cmd: "bad", Match: "m", Seat: "A"},
	} {
		assert(p, r, "NOT_YOURS")
	}
	create := wire.Request{V: 1, Cmd: "new", Match: "m", Seat: "A", CommandID: "create_command_01", Game: "g",
		Config: &wire.Config{Scenario: "s", Seats: []string{"A"}, Variants: wire.Fields{}}}
	assert(f.p, create, "NOT_YOURS")
	check(t, f.AdmitLocked(p, create, table.Decision{}), "")
	assert(p, wire.Request{V: 1, Cmd: "doctor"}, "")
	assert(p, wire.Request{V: 1, Cmd: "rule", Match: "other"}, "NOT_YOURS")
	f.clock = f.clock.Add(time.Minute)
	assert(p, v, "NOT_YOURS")
	retired(t, p, true)
	f.clock = f.clock.Add(-time.Minute)
	assert(p, v, "NOT_YOURS")
	f.RevokeLocked(f.p)
	f.RevokeLocked(f.p)
	assert(f.p, v, "NOT_YOURS")
}

func TestRoleBoundariesAndRepair(t *testing.T) {
	f := setup(t)
	d := f.enable(t, config(1, "L0"))
	ref := f.grant(t, "A", table.Referee, false)
	obs := f.grant(t, "A", table.Observer, false)
	for _, g := range []*table.Grant{ref, obs} {
		for _, cmd := range []string{"view", "log", "why", "wait"} {
			check(t, f.AuthorizeLocked(g, wire.Request{V: 1, Cmd: cmd, Match: "m", Seat: "A"}), "")
		}
		check(t, f.AuthorizeLocked(g, move("bid")), "NOT_YOURS")
		reject(t, f.call(g, req("status", 0)), "NOT_YOURS")
	}
	for _, r := range []wire.Request{req("activity", 1), config(1, "L0"), req("revoke", 1)} {
		reject(t, f.call(d, r), "NOT_YOURS")
	}
	a := move("amend", wire.Step{Name: "reason", IDs: []string{"r"}}, wire.Step{Name: "patch", IDs: []string{"p"}})
	check(t, f.AuthorizeLocked(ref, a), "NOT_YOURS")
	a.Basis = "ctl.amend@4"
	for _, g := range []*table.Grant{obs, d, f.p} {
		check(t, f.AuthorizeLocked(g, a), "NOT_YOURS")
	}
	for _, cmd := range []string{"expand", "preview", "commit"} {
		r := a
		r.Cmd = cmd
		check(t, f.AuthorizeLocked(ref, r), "")
	}
	check(t, f.AdmitLocked(ref, a, table.Decision{Confirmed: true}), "CONFIRM_REQUIRED")
	check(t, f.AdmitLocked(ref, a, decision()), "CONFIRM_REQUIRED")
	check(t, f.AdmitLocked(ref, a, table.Decision{Confirmed: true, Preview: &wire.PreviewData{}}), "")
	check(t, f.AdmitLocked(f.p, req("revoke", 5), table.Decision{}), "NOT_YOURS")
}

func TestLeaseAndRevocation(t *testing.T) {
	for _, input := range []string{"touch", "key", "speech"} {
		t.Run(input, func(t *testing.T) {
			f := setup(t)
			initial := status(t, f, f.p)
			if initial.Policy.Level != "L2" || initial.Policy.Enabled || initial.Delegated || initial.LeaseMs != 0 ||
				initial.Policy.Orders == nil || initial.Policy.Overrides == nil || initial.Channels == nil {
				t.Fatal(initial)
			}
			g := f.enable(t, config(1, "L0"))
			other := f.grant(t, "A", table.Delegate, true)
			if !status(t, f, f.p).Delegated {
				t.Fatal("missing live grant")
			}
			b := f.grant(t, "B", table.Principal, false)
			cfgB := config(1, "L0")
			cfgB.Seat = "B"
			must(t, f.call(b, cfgB))
			peer := f.grant(t, "B", table.Delegate, false)
			r := req("activity", 2)
			r.Input = input
			a := f.call(f.p, r)
			data := must(t, a).(wire.ActivityData)
			if data.LeaseMs != 15000 || data.Ack.CommandID != r.CommandID || a.Rev != 7 || a.Replayed {
				t.Fatal(a)
			}
			retired(t, g, true)
			retired(t, other, true)
			retired(t, peer, false)
			if status(t, f, b).LeaseMs != 0 || status(t, f, f.p).Delegated {
				t.Fatal("lease crossed seats")
			}
			reject(t, f.call(g, req("status", 0)), "NOT_YOURS")
			f.clock = f.clock.Add(15*time.Second - time.Nanosecond)
			replay := f.HandleLocked(f.p, r, wire.Response{Rev: 99})
			must(t, replay)
			if !replay.Replayed || replay.Rev != 7 || status(t, f, f.p).LeaseMs != 1 {
				t.Fatal("duplicate changed lease or base")
			}
			_, code := f.GrantLocked(g.Binding(), time.Minute)
			check(t, code, "LEASE_HELD")
			f.clock = f.clock.Add(time.Nanosecond)
			check(t, f.AdmitLocked(g, move("bid"), decision("operational")), "NOT_YOURS")
			fresh := f.grant(t, "A", table.Delegate, false)
			check(t, f.AdmitLocked(fresh, move("bid"), decision("mechanical")), "CONFIRM_REQUIRED")
			f.ViewedLocked(fresh)
			check(t, f.AdmitLocked(fresh, move("bid"), decision("mechanical")), "")
			must(t, f.call(f.p, config(3, "L0")))
			retired(t, fresh, true)
			fresh = f.grant(t, "A", table.Delegate, false)
			must(t, f.call(f.p, config(3, "L0")))
			retired(t, fresh, false)
			must(t, f.call(f.p, req("revoke", 4)))
			retired(t, fresh, true)
			if status(t, f, f.p).Policy.Enabled {
				t.Fatal("revoke still enabled")
			}
			_, code = f.GrantLocked(g.Binding(), time.Minute)
			check(t, code, "NOT_YOURS")
		})
	}
}

func TestGrantExpiryAndRecheck(t *testing.T) {
	f := setup(t)
	g := f.enable(t, config(1, "L0"))
	r := move("move")
	check(t, f.AuthorizeLocked(g, r), "")
	f.clock = f.clock.Add(time.Hour)
	check(t, f.AdmitLocked(g, r, decision("forced")), "NOT_YOURS")
	p := f.grant(t, "A", table.Principal, false)
	if status(t, f, p).Delegated {
		t.Fatal("stale status")
	}
	retired(t, g, true)
	r.CommandID = ""
	check(t, f.AdmitLocked(p, r, decision()), "MISSING_COMMAND_ID")
	reject(t, f.call(p, req("activity", 0)), "MISSING_COMMAND_ID")
	r = req("activity", 2)
	r.Input = strings.Repeat("x", 4)
	reject(t, f.call(p, r), "USAGE")
	if f.store.syncs != 1 {
		t.Fatal("malformed request reached disk")
	}
}
