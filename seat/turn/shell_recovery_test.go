package turn

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"bge.invalid/engine/wire"
)

func TestShellRecoveryHints(t *testing.T) {
	const bound = "bge turn -m m.1 -s A:2"
	for _, lang := range []string{"en", "zh"} {
		c := ShellConfig{Match: "m.1", Seat: "A:2", Lang: lang, Dir: t.TempDir()}
		for _, env := range []struct{ match, seat, cmd string }{
			{"", "", bound}, {"m.1", "", bound}, {"", "A:2", bound},
			{"other", "A:2", bound}, {"m.1", "B", bound}, {"m.1", "A:2", "bge turn"},
		} {
			t.Setenv("BGE_MATCH", env.match)
			t.Setenv("BGE_SEAT", env.seat)
			for _, code := range []string{"STALE_BASIS", "PROVIDER_FAULT", "BAD_CURSOR", "INTERNAL", "NO_OPTION", "NO_RULES", "USAGE", "NOT_YOURS", "LEASE_HELD"} {
				h := func(_ context.Context, q wire.Request) wire.Response {
					if q.IsWrite() {
						t.Fatal("unexpected write")
					}
					switch code {
					case "INTERNAL":
						if q.Cmd != "view" {
							return wire.Response{}
						}
						fallthrough
					case "STALE_BASIS", "NO_OPTION":
						return wire.Response{V: wire.Version, OK: true, Data: wire.ViewData{}}
					case "NO_RULES":
						return wire.Response{V: wire.Version, OK: true, Data: wire.StatusData{Delegated: true, Policy: wire.Policy{Enabled: true}}}
					}
					return wire.Failure(code)
				}
				args := map[string][]string{
					"STALE_BASIS": {"find", "move"}, "NO_OPTION": {"more"},
					"NO_RULES": {"rules", "R1"}, "USAGE": {"show"}, "INTERNAL": {"rules", "R1"},
				}
				cmd := env.cmd
				if cmd == bound && code != "NO_RULES" && code != "USAGE" {
					cmd += " --wait 0"
				}
				want := strings.ReplaceAll(c.text(code+" "+advice(code), zhAdvice(code)), "bge turn", cmd) + "\n"
				var out strings.Builder
				if exit := Shell(t.Context(), h, c, args[code], &out); exit != wire.ExitRejected || out.String() != want {
					t.Fatalf("%s %s: exit %d, got %q, want %q", lang, code, exit, out.String(), want)
				}
			}
		}
		t.Setenv("BGE_MATCH", "")
		s := shell{cfg: c}
		s.mem = memory{Match: c.Match, Seat: c.Seat, Notes: make([]string, noteCount)}
		if !s.save() {
			t.Fatal("seed notes")
		}
		var out strings.Builder
		h := func(context.Context, wire.Request) wire.Response { panic("unexpected request") }
		if Shell(t.Context(), h, c, []string{"note", "extra"}, &out) != wire.ExitRejected || !strings.Contains(out.String(), bound+" note drop N") {
			t.Fatal("unbound note recovery")
		}
		out.Reset()
		c.Match = "bad;id"
		if Shell(t.Context(), h, c, nil, &out) != wire.ExitUsage || strings.Contains(out.String(), c.Match) {
			t.Fatal("invalid match used in advice")
		}
	}
}

func TestShellRecoveryPending(t *testing.T) {
	t.Setenv("BGE_MATCH", "")
	t.Setenv("BGE_SEAT", "other")
	for _, lang := range []string{"en", "zh"} {
		c := ShellConfig{Match: "m1", Seat: "A", Dir: t.TempDir(), Lang: lang}
		p := wire.Prompt{ID: "choice", Ver: 1, Seat: c.Seat}
		a := wire.Action{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}}
		s := shell{cfg: c, Session: &Session{}}
		s.mem = memory{Match: c.Match, Seat: c.Seat}
		s.mem.Options = []offered{{Prompt: p, Action: a}}
		if !s.save() {
			t.Fatal("seed menu")
		}
		var packet []byte
		calls := 0
		h := func(_ context.Context, q wire.Request) wire.Response {
			r := wire.Response{V: wire.Version, OK: true, Rev: 1}
			switch q.Cmd {
			case "view":
				r.Data = wire.ViewData{View: wire.View{Prompts: []wire.Prompt{p}}}
			case "table":
				r.Data = wire.StatusData{Delegated: true, Policy: wire.Policy{Enabled: true, Level: "L0"}}
			case "preview":
				r.Data = wire.PreviewData{}
			case "commit":
				raw, err := wire.Canonical(q)
				if err != nil || !wire.ValidCommandID(q.CommandID) || calls > 0 && !bytes.Equal(packet, raw) {
					t.Fatal("changed write")
				}
				calls++
				if calls == 1 {
					packet = raw
					return wire.Response{} // lost reply
				}
				return wire.Failure("PROVIDER_FAULT")
			default:
				t.Fatal("unexpected request")
			}
			return r
		}
		const cmd = "bge turn -m m1 -s A --wait 0"
		want := strings.Replace(c.text("OUTCOME_UNKNOWN "+advice("OUTCOME_UNKNOWN"), zhAdvice("OUTCOME_UNKNOWN")), "bge turn", cmd, 1)
		for _, args := range [][]string{{"do", "1"}, nil, {"do", "1"}} {
			var out strings.Builder
			if Shell(t.Context(), h, c, args, &out) != wire.ExitRejected || out.String() != want+"\n" {
				t.Fatalf("unsafe recovery: %q", out.String())
			}
		}
		if calls != 4 || !s.load() || s.mem.Pending == nil || !bytes.Equal(s.mem.Pending.Packet, packet) {
			t.Fatal("lost pending write")
		}
	}
}
