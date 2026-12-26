package main

import (
	"bytes"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/gametest"
	"bge.invalid/engine/wire"
)

// This separate variant deals A's mark at creation, so B acts first.
var dealMarks = []string{"moon", "sun"}

func deal(tx *game.Tx[state], c wire.Config) error {
	if err := setup(tx, c); err != nil {
		return err
	}
	n, err := tx.Draw(wire.Pos(len(dealMarks)), refs())
	if err != nil {
		return err
	}
	return pick().Emit(tx, answer{Mark: dealMarks[n]})
}

func TestHiddenDeals(t *testing.T) {
	rules := spec()
	rules.Setup = deal
	f := bind(rules, "deal-test-v1")
	var first []byte
	seen := make(map[string]bool)
	for i := 0; i < 32; i++ {
		m := gametest.New(t, f, config(), gametest.Seed([32]byte{byte(i)}))
		mark := m.View("A").Panels[0].Props["value"].(string)
		if seen[mark] {
			continue
		}
		seen[mark] = true
		q := choose(t, m, "B", "moon", "hidden")
		q.Cmd, q.CommandID = "preview", ""
		view := m.Must(m.Do(wire.Request{V: 1, Cmd: "view", Match: "test", Seat: "B"}))
		log := m.Must(m.Do(wire.Request{V: 1, Cmd: "log", Match: "test", Seat: "B"}))
		before, err := wire.Canonical([]any{view, log, m.Expand("B", q.Basis, nil), m.Must(m.Do(q))})
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = before
			continue
		}
		if !bytes.Equal(first, before) {
			t.Fatal("B can distinguish hidden deals")
		}
		if len(seen) == len(dealMarks) {
			return
		}
	}
	t.Fatal("seeds did not cover every contrasting deal for A")
}

func TestSetupAndReplay(t *testing.T) {
	cfg := config()
	cfg.Seats = []string{"B", "A"}
	_, r := gametest.Start(t, factory(), wire.Request{V: 1, Cmd: "new", Seat: "B", Match: "test", Game: "GUESS",
		Config: &cfg, CommandID: "guess_invalid_config"})
	if r.Reject == nil || r.Reject.Code != "INVALID_CONFIG" {
		t.Fatal("accepted wrong seat order")
	}

	p, err := game.Define(spec())
	if err != nil {
		t.Fatal(err)
	}
	a, err := start().Fact(state{}, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := pick().Fact(state{Actor: "A"}, answer{Mark: "sun"})
	if err != nil {
		t.Fatal(err)
	}
	before := state{Actor: "B", Mark: "sun"}
	c, err := guess().Fact(before, answer{Mark: "sun", Hit: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := game.CheckCodec(p, config().Seats, []game.Fact{a}, []game.Fact{b}, []game.Fact{c}); err != nil {
		t.Fatal(err)
	}
	for _, seat := range config().Seats {
		if event, err := p.Redact(b, seat); err != nil || event != nil {
			t.Fatal("a pick must produce no event")
		}
	}
	b.Audience = []string{"B"}
	if _, err := p.Reduce(state{Actor: "A"}, b); err == nil {
		t.Fatal("accepted forged audience")
	}
	if event, err := p.Redact(b, "B"); err == nil || event != nil {
		t.Fatal("projected a forged pick")
	}
	wrong, err := guess().Fact(before, answer{Mark: "moon", Hit: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Reduce(before, wrong); err == nil {
		t.Fatal("accepted forged score")
	}
}
