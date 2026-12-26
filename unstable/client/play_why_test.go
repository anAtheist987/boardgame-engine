package client

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	trialgame "bge.invalid/engine/examples/demo"
	"bge.invalid/engine/gate/testgame"
	"bge.invalid/engine/host"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/plugin"
)

// Exercise the bound host's real edition lookup, without a listener or a game home.
func whySeat(t *testing.T, game plugin.Game, lang string, out *bytes.Buffer) *session {
	t.Helper()
	op, err := host.Open(t.Context(), host.Config{
		Dir: t.TempDir(), Games: plugin.Compose(game), CatalogRoot: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := op.Close(); err != nil {
			t.Error(err)
		}
	})
	b := host.Binding{Match: "m1", Seat: "A", Role: host.Principal, Create: true}
	creator, code := op.Grant(b, time.Minute)
	if code != "" {
		t.Fatal(code)
	}
	r := creator.Do(t.Context(), wire.Request{V: 1, Cmd: "new", Game: game.ID, Match: b.Match,
		Seat: b.Seat, CommandID: "why_create_00001", Config: &game.GateSetups[0]})
	op.Revoke(creator)
	if !r.OK {
		t.Fatal(r.Reject.Code)
	}
	b.Create = false
	seat, code := op.Grant(b, time.Minute)
	if code != "" {
		t.Fatal(code)
	}
	return &session{ctx: t.Context(), match: b.Match, seat: b.Seat, call: seat.Do, out: out,
		output: Output{Human: true, Plain: true, Command: "play", Lang: lang}}
}

func TestPlayWhyMissingEdition(t *testing.T) {
	for _, lang := range []string{"en", "zh"} {
		t.Run(lang, func(t *testing.T) {
			game := testgame.Plugin()
			game.Books = []string{game.ID} // Admitted, but the catalog directory is empty.
			var out bytes.Buffer
			s := whySeat(t, game, lang, &out)
			// Ask again during the route preview, then confirm it on the same seat.
			input := "l 0\nwhy 1\nwhy\nr\n1\n1\nwhy 1\ny\nq\n"
			if exit := s.run(strings.NewReader(input)); exit != wire.ExitOK || !s.done || s.rev != 2 {
				t.Fatalf("exit %d, revision %d, done %t", exit, s.rev, s.done)
			}
			o := s.output
			missing := string(o.screen(o.guided(wire.Failure("RULES_PINNED"), "")))
			containsAll(t, out.String(), o.line("TURN.why", "{number}", "1"),
				strings.Repeat(missing+o.line("TURN.menu")+"\n", 3), missing+o.line("TURN.confirm"))
		})
	}
}

func TestPlayWhyAvailableEdition(t *testing.T) {
	var out bytes.Buffer
	s := whySeat(t, trialgame.Game(), "en", &out)
	if exit := s.run(strings.NewReader("why 1\nwhy 99\n1\ny\nwhy\nq\n")); exit != wire.ExitOK || !s.gameOver {
		t.Fatal(exit, s.rev)
	}
	o := s.output
	containsAll(t, out.String(), o.line("EVENT.created", "{number}", "1"),
		o.guidance("", "UNKNOWN_REF.why_event_missing").What, o.line("EVENT.self_finish", "{number}", "2"))
}

func TestPlayWhyFailureBoundaries(t *testing.T) {
	for _, code := range []string{"INTERNAL", "STORE_FAULT", "PROVIDER_FAULT", "NOT_YOURS"} {
		t.Run(code, func(t *testing.T) {
			transcript(t, "why 1\n1\ny\n", "view expand why", wire.ExitCode(code),
				func(ctx context.Context, req wire.Request) wire.Response {
					if req.Cmd == "why" {
						return wire.Failure(code)
					}
					return demo(ctx, req)
				})
		})
	}
	// A pin failure on a write must still stop play.
	transcript(t, "1\ny\nq\n", "view expand preview commit", wire.ExitInternal,
		func(ctx context.Context, req wire.Request) wire.Response {
			if req.IsWrite() {
				return wire.Failure("RULES_PINNED")
			}
			return demo(ctx, req)
		})
}
