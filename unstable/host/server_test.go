package host

import (
	"context"
	"errors"
	"testing"
	"time"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
)

func openServer(t *testing.T, dir string) *Server {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s.Close() != nil {
			t.Error("close failed")
		}
	})
	return s
}

func principal(t *testing.T, s *Server) *table.Grant {
	t.Helper()
	g, code := s.Grant(table.Binding{Match: "m1", Seat: "A", Role: table.Principal, Create: true}, time.Minute)
	if code != "" || g == nil {
		t.Fatal("grant:", code)
	}
	return g
}

func TestFreshGrantAndTableRestart(t *testing.T) {
	dir := t.TempDir()
	s := openServer(t, dir)
	ctx := t.Context()
	req := wire.Request{V: 1, Cmd: "table", Match: "m1", Seat: "A", Op: "status"}
	if s.Handler(nil)(ctx, req).ExitCode() != 4 {
		t.Fatal("nil grant")
	}
	g := principal(t, s)
	h := s.Handler(g)
	status := h(ctx, req)
	if !status.OK || status.Rev != 0 || !transport.Matches(req, status) {
		t.Fatalf("status: %+v", status.Reject)
	}
	for _, pair := range [][2]string{{"m1", "B"}, {"M1", "A"}} {
		cross := req
		cross.Match, cross.Seat = pair[0], pair[1]
		if res := h(ctx, cross); res.ExitCode() != 4 || res.Rev != 0 {
			t.Fatal("crossed binding")
		}
	}
	req.Op = "activity"
	req.CommandID = "speech_test_0001"
	req.Input = "speech"
	first := h(ctx, req)
	if !first.OK || !transport.Matches(req, first) || first.Replayed {
		t.Fatalf("activity: %+v", first.Reject)
	}
	s.Revoke(g)
	if res := h(ctx, req); res.ExitCode() != 4 || res.Replayed {
		t.Fatal("revoked replay")
	}
	if s.Close() != nil {
		t.Fatal("close")
	}
	restarted := openServer(t, dir)
	if restarted.Handler(g)(ctx, req).ExitCode() != 4 {
		t.Fatal("revived grant")
	}
	h = restarted.Handler(principal(t, restarted))
	retry := h(ctx, req)
	if !retry.OK || !transport.Matches(req, retry) || !retry.Replayed {
		t.Fatalf("retry: %+v", retry.Reject)
	}
	req.Input = "touch"
	if res := h(ctx, req); res.Reject == nil || res.Reject.Code != "ID_REUSE" {
		t.Fatal("changed packet accepted")
	}
}

func TestExclusiveOpenAndEmptyRegistry(t *testing.T) {
	dir := t.TempDir()
	s := openServer(t, dir)
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Millisecond)
	defer cancel()
	if other, err := Open(ctx, dir); !errors.Is(err, context.DeadlineExceeded) {
		if other != nil {
			other.Close()
		}
		t.Fatal("second owner did not wait")
	}
	if len(s.Games()) != 0 {
		t.Fatal("registered game")
	}
	h := s.Handler(principal(t, s))
	r := newRequest()
	if got := h(t.Context(), r); got.Reject == nil || got.Reject.Code != "UNSUPPORTED" {
		t.Fatalf("unavailable game: %+v", got.Reject)
	}
	view := wire.Request{V: 1, Cmd: "view", Match: r.Match, Seat: r.Seat}
	if got := h(t.Context(), view); got.ExitCode() != 4 {
		t.Fatal("unknown match")
	}
}

func newRequest() wire.Request {
	return wire.Request{V: 1, Cmd: "new", Game: "TEST", Match: "m1", Seat: "A", CommandID: "host_create_0001",
		Config: &wire.Config{Seats: []string{"A"}, Scenario: "single", Variants: wire.Fields{}}}
}

func TestBuiltinRulesWithoutInstallation(t *testing.T) {
	s := openServer(t, t.TempDir())
	s.registry.root = ""
	for game, ref := range map[string]string{"DEMO": "DEMO:rules#1", "BGE": "BGE:wire#basis"} {
		req := wire.Request{V: 1, Cmd: "rule", Game: game, Ref: ref}
		r := s.Public(t.Context(), req)
		data, ok := r.Data.(wire.RuleData)
		if !ok || !r.OK || data.Entry.Ref != ref || data.Entry.Text == "" {
			t.Fatalf("missing built-in rule for %s", game)
		}
	}
	if _, err := s.LoadIndex("", "DEMO", "obsolete"); err == nil {
		t.Fatal("accepted an unrecognized edition")
	}
	if _, err := s.LoadIndex("", "OTHER", ""); err == nil {
		t.Fatal("accepted a book without a trusted installation")
	}
}
