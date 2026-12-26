// Overlay into the private package to exercise its real unexported provider.
// From the repository root run go test -overlay=engine/game/testdata/his.json -run TestSlim ./games/his/play
package play

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/toolkit/secret"
	"bge.invalid/engine/wire"
)

func slimShapes() []game.Shape {
	id := func(v any) bool { s, ok := v.(string); return ok && wire.ValidID(s) }
	flag := func(v any) bool { _, ok := v.(bool); return ok }
	count := func(v any) bool { _, a := v.(int); _, b := v.(int64); return a || b }
	var shapes []game.Shape
	add := func(ns, kind string, fields ...string) {
		shape := game.Shape{Namespace: ns, Kind: kind}
		for _, name := range fields {
			f := game.Field{Name: name, Check: count}
			switch name {
			case "origin", "destination", "power", "space", "besieger", "winner", "leader":
				f.Check = id
			case "inside", "success":
				f.Check = flag
			case "declared", "immobile":
				f.Check, f.Optional = flag, true
			}
			shape.Fields = append(shape.Fields, f)
		}
		shapes = append(shapes, shape)
	}
	add("entity", "leader", "inside", "declared", "immobile", "battle", "command")
	add("entity", "regular", "inside", "declared", "immobile")
	add("entity", "cavalry", "inside", "declared", "immobile")
	add("entity", "card")
	add("event", "foul_weather_applied", "cpLost", "cpRemaining")
	add("event", "gout_applied", "leader", "cpLost", "cpRemaining")
	add("event", "move_declared", "origin", "destination", "regulars", "cavalry", "cpRemaining")
	for _, kind := range []string{"response_passed", "interception_declined", "avoid_battle_declined", "withdrawal_declined", "battle_response_passed", "combat_card_passed"} {
		add("event", kind)
	}
	add("event", "interception_rolled", "origin", "rawSum", "modifier", "modifiedTotal", "success")
	add("event", "interceptors_placed", "power", "destination")
	add("event", "movers_placed", "destination")
	add("event", "avoid_battle_rolled", "rawSum", "modifier", "modifiedTotal", "success", "destination")
	add("event", "withdrew_into_fortification", "space", "unitsInside")
	add("event", "siege_started", "space", "besieger")
	add("event", "field_battle_started", "attackerDice", "defenderDice")
	add("event", "field_battle_rolled", "attackerDice", "defenderDice", "attackerHits", "defenderHits", "winner")
	add("event", "casualties_taken", "power", "eliminated")
	add("event", "retreated", "destination", "regulars")
	return shapes
}

func slimProvider(t *testing.T) game.Provider[State] {
	t.Helper()
	p := provider{}
	pack := func(s State) (snapshot, error) {
		h, err := s.hands.Encode()
		return snapshot{State: s, Hands: h}, err
	}
	unpack := func(x snapshot) (State, error) {
		s := x.State
		if s.Version == 0 {
			// Only the exact zero snapshot can round-trip through this branch.
			return State{}, nil
		}
		h, err := secret.Decode(x.Hands)
		if err != nil {
			return State{}, err
		}
		s.hands = h
		if !s.validHand(x.Hands) {
			return State{}, fault()
		}
		return s, s.check()
	}
	q, err := game.Define(game.Spec[State]{
		Setup: p.Setup, Expand: p.Expand, Apply: p.Apply, Reduce: p.Reduce, Observe: p.Observe, Redact: p.Redact,
		Shapes: slimShapes(), Codec: game.Snapshot(pack, unpack),
		Turn: func(s State) (*game.Turn, error) {
			if s.Head.At == done {
				return nil, nil
			}
			actor := string(s.Head.Actor)
			ds, err := p.Decisions(s, actor)
			if err != nil || len(ds) != 1 {
				return nil, fault()
			}
			return &game.Turn{Actor: actor, Where: []string{"impulse", string(s.Head.At)}, Decision: ds[0]}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func slimEqual(t *testing.T, what string, a, b any) {
	t.Helper()
	left, e := wire.Canonical(a)
	right, f := wire.Canonical(b)
	if e != nil || f != nil || !bytes.Equal(left, right) {
		t.Fatalf("%s differs (%v, %v)", what, e, f)
	}
}

func slimPosition(t *testing.T, q game.Provider[State], s State) {
	t.Helper()
	p := provider{}
	want, e := p.Encode(s)
	got, f := q.Encode(s)
	if e != nil || f != nil || !bytes.Equal(got, want) {
		t.Fatal("snapshot mismatch", e, f)
	}
	a, e := p.Decode(got)
	b, f := q.Decode(want)
	if e != nil || f != nil {
		t.Fatal("cross decode", e, f)
	}
	for _, v := range []State{a, b} {
		raw, err := p.Encode(v)
		if err != nil || !bytes.Equal(raw, want) {
			t.Fatal("lost state or hand on decode", err)
		}
	}
	for _, bad := range [][]byte{append(slices.Clone(got), ' '), []byte("{}"), append(slices.Clone(got[:len(got)-1]), []byte(`,"extra":1}`)...)} {
		_, e := p.Decode(bad)
		_, f := q.Decode(bad)
		if e == nil || f == nil {
			t.Fatal("accepted changed snapshot")
		}
	}
	for _, seat := range s.Seats {
		u, e := p.Status(a, seat)
		v, f := q.Status(b, seat)
		if e != nil || f != nil {
			t.Fatal("status error", e, f)
		}
		slimEqual(t, "status", u, v)
		d, e := p.Decisions(a, seat)
		h, f := q.Decisions(b, seat)
		if e != nil || f != nil {
			t.Fatal("decision error", e, f)
		}
		slimEqual(t, "decisions", d, h)
		view, e := p.Observe(a, seat)
		if e != nil {
			t.Fatal(e)
		}
		for _, entity := range view.Entities {
			slimFields(t, q, "entity", entity.Kind, entity.Facets)
		}
		for _, panel := range view.Panels {
			slimFields(t, q, "panel", panel.Widget, panel.Props)
		}
	}
}

func slimFields(t *testing.T, q game.Provider[State], ns, kind string, fields wire.Fields) {
	t.Helper()
	p := provider{}
	if !p.Allow(ns, kind, fields) || !q.Allow(ns, kind, fields) {
		t.Fatal("rejected valid fields", kind)
	}
	bad := maps.Clone(fields)
	bad["extra"] = true
	if p.Allow(ns, kind, bad) || q.Allow(ns, kind, bad) {
		t.Fatal("accepted extra field", kind)
	}
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		bad := maps.Clone(fields)
		delete(bad, k)
		if p.Allow(ns, kind, bad) != q.Allow(ns, kind, bad) {
			t.Fatal("required field mismatch", kind, k)
		}
		bad[k] = nil
		if p.Allow(ns, kind, bad) || q.Allow(ns, kind, bad) {
			t.Fatal("accepted nil", kind, k)
		}
	}
}

func TestSlimTape(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/swarm/lanes/kernel/profile/inputs/his.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	rows := bytes.Split(bytes.TrimSpace(raw), []byte{'\n'})
	if len(rows) != 15 {
		t.Fatal("short tape changed")
	}
	q := slimProvider(t)
	base := Factory()
	next := game.Bind(q, base.Versions, base.Privacy)
	var seed [32]byte
	for i := range seed {
		seed[i] = 1
	}
	var a, b, replay exec.Engine
	var s State
	for i, line := range rows {
		r, err := wire.DecodeRequest(bytes.TrimSpace(line))
		if err != nil {
			t.Fatal(i, err)
		}
		if i == 0 {
			open := func(f game.Factory) exec.Engine {
				e, err := f.Open(r.Match, *r.Config, seed)
				if err != nil {
					t.Fatal(err)
				}
				return e
			}
			a, b, replay = open(base), open(next), open(next)
		} else {
			preview := r
			preview.Cmd, preview.CommandID = "preview", ""
			x, y := a.Prepare(preview, nil), b.Prepare(preview, nil)
			if !x.Result.OK || !y.Result.OK {
				t.Fatal("preview failed", i)
			}
			slimEqual(t, "preview", x.Result, y.Result)
		}
		x, y := a.Prepare(r, nil), b.Prepare(r, nil)
		if !x.Result.OK || !y.Result.OK || x.Step == nil || y.Step == nil {
			t.Fatal("failed row", i, x.Result.Reject, y.Result.Reject)
		}
		slimEqual(t, "response", x.Result, y.Result)
		slimEqual(t, "step", x.Step, y.Step)
		if x.Publish() != nil || y.Publish() != nil || replay.Replay(r, x.Result, x.Step) != nil {
			t.Fatal("publish or replay", i)
		}
		want, err := a.Checkpoint()
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range []exec.Engine{b, replay} {
			got, err := e.Checkpoint()
			if err != nil || !bytes.Equal(want, got) {
				t.Fatal("checkpoint divergence", i, err)
			}
		}
		var facts []game.Fact
		if err = json.Unmarshal(x.Step.Facts, &facts); err != nil {
			t.Fatal(err)
		}
		for _, fact := range facts {
			s, err = q.Reduce(s, fact)
			if err != nil {
				t.Fatal(i, err)
			}
			for _, seat := range s.Seats {
				ev, err := q.Redact(fact, seat)
				if err != nil {
					t.Fatal(err)
				}
				if ev != nil {
					slimFields(t, q, "event", ev.Kind, ev.Fields)
				}
			}
		}
		slimPosition(t, q, s)
	}
	if s.Head.At != done {
		t.Fatal("tape did not finish")
	}
}

func TestSlimHidden(t *testing.T) {
	q := slimProvider(t)
	slimPosition(t, q, State{})
	c := ottomanOpening(bookScenario, 1)
	c.Variants["hiddenHands"] = true
	x := &trial{}
	if err := setup(x, c); err != nil {
		t.Fatal(err)
	}
	x.act(t, Ottoman, fullMove())
	if len(x.state.hands.Observe("hapsburg")) != 1 || x.state.Head.At != respond {
		t.Fatal("missing secret interrupt")
	}
	slimPosition(t, q, x.state)
	raw, err := q.Encode(x.state)
	if err != nil {
		t.Fatal(err)
	}
	var v snapshot
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	v.Hands, err = (secret.Store{}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	bad, err := wire.Canonical(v)
	if err != nil || bytes.Equal(bad, raw) {
		t.Fatal("missing hand mutation", err)
	}
	if _, err = q.Decode(bad); err == nil {
		t.Fatal("accepted a dropped hand")
	}
	if _, err = (provider{}).Decode(bad); err == nil {
		t.Fatal("control accepted a dropped hand")
	}
}
