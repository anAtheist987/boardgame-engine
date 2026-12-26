package play

import (
	"fmt"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/wire"
)

// The secret assignment is the only difference. Keep both matches on the
// real host path for revisions, prompt issuance, hints, readiness and logs.
type hiddenTwin struct {
	game.Provider[State]
	card string
}

func (p hiddenTwin) Reduce(s State, f game.Fact) (State, error) {
	n, err := p.Provider.Reduce(s, f)
	if err == nil && f.Kind == "his_setup" {
		n.VariableHand = true
		n.hands, err = n.hands.Put(responseKey(), wire.Fields{"card": p.card})
	}
	return n, err
}

func slimOpen(t *testing.T, p game.Provider[State], cfg wire.Config, seed [32]byte) exec.Engine {
	t.Helper()
	base := Factory()
	e, err := game.Bind(p, base.Versions, base.Privacy).Open("test", cfg, seed)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestSlimPrivateTiming(t *testing.T) {
	p := hisRules(t)
	cfg := ottomanOpening(bookScenario, 1)
	cfg.Variants["hiddenHands"] = true
	t.Run("book", func(t *testing.T) { checkTiming(t, p, p, cfg, fullMove()) })
	// Also inject the response slot into the four-seat lab opening so
	// three independent non-actors witness the same interrupt.
	t.Run("four seats", func(t *testing.T) {
		cfg := wire.Config{Scenario: labScenario, Seats: []string{"protestant", "hapsburg", "france", "papacy"}}
		checkTiming(t, p, hiddenTwin{p, weather}, cfg, clearMove("pressburg", "vienna", 4))
	})
}

func checkTiming(t *testing.T, p, first game.Provider[State], cfg wire.Config, move wire.Action) {
	a, b := slimOpen(t, first, cfg, [32]byte{}), slimOpen(t, hiddenTwin{p, gout}, cfg, [32]byte{})
	both := []exec.Engine{a, b}
	read := func(e exec.Engine, r wire.Request) wire.Response {
		t.Helper()
		r.V, r.Match = 1, "test"
		out := e.Prepare(r, nil)
		if !out.Result.OK || out.Durable {
			t.Fatal(r.Cmd, out.Result.Reject)
		}
		return out.Result
	}
	view := func(e exec.Engine, seat string) wire.Response { return read(e, wire.Request{Cmd: "view", Seat: seat}) }
	var old string
	for i, action := range []wire.Action{{}, move, choose("response.pass")} {
		r := wire.Request{V: 1, Cmd: "new", Game: "HIS", Seat: cfg.Seats[0], Match: "test", Config: &cfg, CommandID: fmt.Sprintf("private_twin_%04d", i)}
		if i != 0 {
			seat := cfg.Seats[i-1]
			prompt := view(a, seat).Data.(wire.ViewData).View.Prompts[0]
			basis := fmt.Sprintf("%s@%d", prompt.ID, prompt.Ver)
			if i == 1 {
				old = basis
			}
			r = wire.Request{V: 1, Cmd: "commit", Match: "test", Seat: seat, Basis: basis, Action: &action, CommandID: r.CommandID}
		}
		for _, e := range both {
			out := e.Prepare(r, nil)
			if !out.Result.OK || out.Publish == nil || out.Publish() != nil {
				t.Fatal(i, out.Result.Reject)
			}
		}
		for _, seat := range cfg.Seats {
			x, y := view(a, seat), view(b, seat)
			if seat == responseKey().Owner {
				if !p.Allow("entity", "card", wire.Fields{}) || sameBody(x.Data, y.Data) {
					t.Fatal("control: hand did not change")
				}
				slimEqual(t, "private face cannot change public timing", x.Now, y.Now)
				slimEqual(t, "owner hints", x.Next, y.Next)
				slimEqual(t, "owner prompt versions", x.Data.(wire.ViewData).View.Prompts, y.Data.(wire.ViewData).View.Prompts)
				if i == 1 {
					actor := x.Data.(wire.ViewData).View.Prompts[0]
					req := wire.Request{Cmd: "expand", Seat: seat, Basis: fmt.Sprintf("%s@%d", actor.ID, actor.Ver)}
					if sameBody(read(a, req), read(b, req)) {
						t.Fatal("control: hidden options unchanged")
					}
				}
				continue
			}
			slimEqual(t, "view, hints, phase, wait, prompts and revisions", x, y)
			for _, prompt := range x.Data.(wire.ViewData).View.Prompts {
				req := wire.Request{Cmd: "expand", Seat: seat, Basis: fmt.Sprintf("%s@%d", prompt.ID, prompt.Ver)}
				slimEqual(t, "unchanged legal options and basis", read(a, req), read(b, req))
			}
			for after := int64(0); after <= x.Rev; after++ {
				u, c := a.Ready(seat, &after)
				v, d := b.Ready(seat, &after)
				if u != v || c != d {
					t.Fatal("wait timing changed")
				}
				for _, cmd := range []string{"wait", "log"} {
					req := wire.Request{Cmd: cmd, Seat: seat, After: &after}
					if cmd == "wait" {
						req.Timeout = 1
					}
					slimEqual(t, cmd, read(a, req), read(b, req))
				}
			}
			if i > 0 && seat == cfg.Seats[0] {
				for _, e := range both {
					if code := e.Check(wire.Request{Match: "test", Cmd: "expand", Seat: seat, Basis: old}); code != "STALE_BASIS" {
						t.Fatal("old basis", code)
					}
				}
			}
		}
	}
}
