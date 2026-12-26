package turn

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"slices"
	"strconv"
	"testing"
	"time"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/seat/launcher"
	"bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
)

// Only tests provision the disposable authority. Each client below is
// passed its own delegate handler and public match setup.
type fixture struct {
	server              *host.Server
	config              Config
	principal, delegate transport.Handler
	grant               *table.Grant
}

func request(cmd, seat string) wire.Request {
	return wire.Request{V: 1, Cmd: cmd, Match: "m1", Seat: seat}
}
func must(t *testing.T, h transport.Handler, q wire.Request) wire.Response {
	t.Helper()
	r := h(t.Context(), q)
	if !r.OK || r.Replayed || !transport.Matches(q, r) {
		code := "bad response"
		if r.Reject != nil {
			code = r.Reject.Code
		}
		t.Fatalf("%s %s failed (%s)", q.Cmd, q.Op, code)
	}
	return r
}

func setup(t *testing.T, f exec.Factory, seats ...string) map[string]*fixture {
	t.Helper()
	server, err := host.Open(t.Context(), t.TempDir(), f)
	if err != nil {
		t.Fatal("open host")
	}
	t.Cleanup(func() {
		if server.Close() != nil {
			t.Error("close host")
		}
	})
	cfg := wire.Config{Scenario: "single", Seats: seats, Variants: wire.Fields{}}
	pin := f.Versions
	clients := map[string]*fixture{}
	for i, seat := range seats {
		g, code := server.Grant(table.Binding{Match: "m1", Seat: seat, Role: table.Principal, Create: true}, 20*time.Minute)
		if code != "" {
			t.Fatal(code)
		}
		h := server.Handler(g)
		if i == 0 {
			q := request("new", seat)
			q.Game, q.Config, q.CommandID = pin.Game, &cfg, rand.Text()
			must(t, h, q)
		}
		q := request("table", seat)
		q.Op, q.CommandID = "configure", rand.Text()
		q.Policy = &wire.Policy{Enabled: true, Level: "L0", Overrides: map[string]string{}, Orders: []wire.Order{}}
		must(t, h, q)
		d, code := server.Grant(table.Binding{Match: "m1", Seat: seat, Role: table.Delegate}, 20*time.Minute)
		if code != "" {
			t.Fatal(code)
		}
		clients[seat] = &fixture{server, Config{Match: "m1", Seat: seat}, h, server.Handler(d), d}
	}
	return clients
}

func start(t *testing.T, c Config, h transport.Handler) *Session {
	t.Helper()
	s, err := New(t.Context(), h, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}
func command(t *testing.T, s *Session, line string, want ...string) reply {
	t.Helper()
	data := s.Command(line)
	var got reply
	if json.Unmarshal(data, &got) != nil || len(data) != got.Bytes || data[len(data)-1] != '\n' {
		t.Fatal("invalid line or byte count")
	}
	if len(want) > 0 && !slices.Contains(want, got.Result) {
		t.Fatalf("%s got %s, wanted %v", line, got.Result, want)
	}
	return got
}
func TestRecovery(t *testing.T) {
	for _, lost := range []int{1, 2, 3} {
		t.Run(strconv.Itoa(lost), func(t *testing.T) {
			f := setup(t, demo.Factory(), "A")["A"]
			var first []byte
			var receipt wire.CommitReceipt
			sends, fresh := 0, 0
			h := func(ctx context.Context, q wire.Request) wire.Response {
				r := f.delegate(ctx, q)
				if !q.IsWrite() {
					return r
				}
				sends++
				packet, _ := wire.Canonical(q)
				if sends == 1 {
					first = packet
				}
				if !bytes.Equal(packet, first) || !r.OK || !transport.Matches(q, r) {
					t.Error("recovery changed packet or receipt")
					return wire.Failure("INTERNAL")
				}
				if !r.Replayed {
					fresh++
					receipt = *r.Receipt
				}
				if *r.Receipt != receipt {
					t.Error("receipt drift")
				}
				if lost == 3 && sends == 1 {
					r.Receipt.CommandID = rand.Text()
					return r
				}
				if lost != 3 && sends <= lost {
					return wire.Failure("OUTCOME_UNKNOWN")
				}
				return r
			}
			s := start(t, f.config, h)
			a := command(t, s, "next", "prompt")
			if len(a.Options) != 1 || a.More || a.Options[0].Path != "finish" {
				t.Fatal("DEMO menu")
			}
			command(t, s, "do 1", "SHOW_REQUIRED")
			command(t, s, "show 1", "preview")
			command(t, s, "do 2", "SHOW_REQUIRED")
			if sends != 0 {
				t.Fatal("unconfirmed singleton write")
			}
			if lost == 2 {
				command(t, s, "do 1", "OUTCOME_UNKNOWN")
				command(t, s, "next", "OUTCOME_UNKNOWN")
				command(t, s, "do 2", "OUTCOME_UNKNOWN")
				if sends != 2 {
					t.Fatal("pending packet replaced")
				}
			}
			done := command(t, s, "do 1", "terminal")
			if !done.Replayed || done.Receipt == nil || *done.Receipt != receipt || fresh != 1 || len(done.Changes) != 1 {
				t.Fatal("unconfirmed recovery")
			}
			log := must(t, f.principal, request("log", "A")).Data.(wire.LogData)
			if len(log.Events) != 2 || log.Events[1].Event.Kind != "ended" {
				t.Fatal("durable effect count")
			}
			if len(command(t, s, "next", "terminal").Changes) != 0 {
				t.Fatal("event repeated")
			}
		})
	}
}

func TestStaleAndRevoked(t *testing.T) {
	// Exercise the white-box retirement check from the private waiting
	// fixture here too. Park after catching up to a real log, then revoke.
	f := setup(t, demo.Factory(), "A")["A"]
	f.config.WaitMS = 3000
	waited := false
	parked := start(t, f.config, func(ctx context.Context, q wire.Request) wire.Response {
		if q.Cmd == "wait" {
			waited = true
			f.server.Revoke(f.grant)
		}
		r := f.delegate(ctx, q)
		if q.Cmd == "view" {
			d := r.Data.(wire.ViewData)
			d.View.Prompts = nil
			r.Data = d
		}
		return r
	})
	command(t, parked, "next", "NOT_YOURS")
	parked.mu.Lock()
	cleared := len(parked.log) == 0 && parked.menu == nil
	parked.mu.Unlock()
	if !waited || !cleared {
		t.Fatal("did not retire a waiting session cleanly")
	}

	for _, mode := range []string{"stale", "revoke", "switch"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t, demo.Factory(), "A")["A"]
			s := start(t, f.config, func(ctx context.Context, q wire.Request) wire.Response {
				if q.IsWrite() {
					t.Error("stale write")
				}
				return f.delegate(ctx, q)
			})
			command(t, s, "next", "prompt")
			command(t, s, "show 1", "preview")
			switch mode {
			case "stale":
				q := request("commit", "A")
				q.Basis, q.Action, q.CommandID = "p1@1", &wire.Action{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}}, rand.Text()
				must(t, f.principal, q)
				command(t, s, "do 1", "STALE_BASIS")
				command(t, s, "next", "terminal")
			case "revoke":
				f.server.Revoke(f.grant)
				command(t, s, "do 1", "NOT_YOURS")
			case "switch":
				s.Close()
				command(t, s, "do 1", "cancelled")
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.menu != nil || mode != "stale" && (len(s.log) > 0) {
				t.Fatal("retained private state")
			}
		})
	}
}

func TestDelegateRelay(t *testing.T) {
	f := setup(t, demo.Factory(), "A")["A"]
	relay, err := launcher.StartRelay(t.Context(), launcher.Binding{
		Match: "m1", Seat: "A", Role: launcher.Delegate, Revoked: f.grant.Done(), Expires: f.grant.Expires(),
	}, f.delegate)
	if err != nil {
		t.Fatal("delegate relay unavailable")
	}
	t.Cleanup(func() {
		if relay.Close() != nil {
			t.Error("relay close")
		}
	})
	t.Setenv("BGE_ENDPOINT", relay.Endpoint())
	bound, err := launcher.PilotHandler()
	if err != nil {
		t.Fatal("delegate resolution")
	}
	s := start(t, f.config, bound)
	command(t, s, "next", "prompt")
	t.Setenv("BGE_ENDPOINT", "")
	command(t, s, "show 1", "preview")
	if command(t, s, "do 1", "terminal").Receipt == nil {
		t.Fatal("missing relay receipt")
	}
}
