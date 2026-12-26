package exec_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/game"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/toolkit/im"
)

// The actor opens an interrupt, then a race, then a sealed draft.
// Only the owner sees the hand and draft. Nonces are deliberately lossy.
type handState struct {
	Seats  im.Vec[string]
	Hands  im.Map[string, im.Vec[int64]]
	Draft  im.Map[string, im.Opt[int64]]
	Sealed im.Set[string]
	Phase  string
	nonce  string
}

func handCodec() game.Codec[handState] {
	return game.Persistent(func(s handState) error {
		if s.Seats.Len() < 2 || s.Phase == "" {
			return errors.New("bad deal")
		}
		return nil
	})
}
func (s handState) card(seat string) int64  { h, _ := s.Hands.Get(seat); return h.At(0) }
func (s handState) draft(seat string) int64 { d, _ := s.Draft.Get(seat); return d.Or(0) }
func (s handState) choice(seat string) string {
	switch s.Phase {
	case "all":
		if s.draft(seat) == 0 {
			return "draft.add"
		}
		return "draft.seal"
	case "any":
		return "take"
	}
	return s.Phase
}

// fmt's recursive Go representation includes private fields and backing
// pages. No subject JSON method, CanonicalValue or provider codec is used.
type retained struct {
	value  any
	before string
}

func witness(v any) retained       { return retained{v, fmt.Sprintf("%#v", v)} }
func (v retained) unchanged() bool { return fmt.Sprintf("%#v", v.value) == v.before }

type handGame struct {
	watch            bool
	held             []retained
	reuse            bool
	where            []string
	event            wire.VisibleEvent
	tracks           []wire.Track
	ds               []exec.Decision
	node             []wire.Option
	buffer, input    []byte
	fields           wire.Fields
	donor            im.Vec[int64]
	first            handState
	decoded, encoded int
}

func (p *handGame) keep(v any) {
	if p.watch {
		p.held = append(p.held, witness(v))
	}
}
func (p *handGame) verify(t testing.TB) {
	t.Helper()
	if p.watch && len(p.held) == 0 {
		t.Fatal("missing witnesses")
	}
	for i, v := range p.held {
		if !v.unchanged() {
			t.Fatalf("retained value %d %T drifted", i, v.value)
		}
	}
	p.held = nil
}
func (p *handGame) head(s handState) {
	p.keep(s)
	if s.nonce != "" {
		panic("unnormalized")
	}
}
func (p *handGame) Encode(s handState) ([]byte, error) {
	p.keep(s)
	p.encoded++
	b, err := handCodec().Encode(s)
	if p.reuse {
		p.buffer = append(p.buffer[:0], b...)
		return p.buffer, err
	}
	p.keep(b)
	return b, err
}
func (p *handGame) Decode(b []byte) (handState, error) {
	p.decoded++
	if p.reuse {
		clear(p.input)
		p.input = b
	} else {
		p.keep(b)
	}
	s, err := handCodec().Decode(b)
	p.head(s)
	return s, err
}
func (p *handGame) Setup(tx *exec.Tx[handState], cfg wire.Config) error {
	p.keep(cfg)
	p.keep(tx.Read())
	n, err := tx.Draw(99, wire.Refs{ref})
	if err != nil {
		return err
	}
	return tx.Emit(fact("deal", body{Seats: cfg.Seats, Amount: n + 1}))
}
func (p *handGame) Reduce(s handState, f exec.Fact) (out handState, err error) {
	p.keep(s)
	p.keep(f)
	defer func() { p.keep(out) }()
	var b body
	if err = json.Unmarshal(f.Body, &b); err != nil {
		return
	}
	switch f.Kind {
	case "deal":
		s.Seats = im.VecFrom(b.Seats)
		for i, k := range b.Seats {
			h := im.VecOf(b.Amount + int64(i))
			if i == 0 && p.donor.Len() > 0 {
				h = p.donor
			}
			s.Hands = s.Hands.Put(k, h)
		}
		s.Phase = "plan"
	case "identity":
		return s, nil
	case "retain":
		return p.first, nil
	case "plan":
		s.Phase = "interrupt"
	case "interrupt":
		s.Phase = "resume"
	case "resume":
		s.Phase = "any"
	case "take":
		s.Phase = "all"
	case "draft.add":
		s.Draft = s.Draft.Put(b.Seat, im.Some(s.card(b.Seat)))
	case "draft.seal":
		s.Sealed = s.Sealed.With(b.Seat)
		if s.Sealed.Len() == s.Seats.Len() {
			h, _ := s.Hands.Get(b.Seat)
			s.Hands = s.Hands.Put(b.Seat, h.Set(0, b.Amount+1))
			s.Phase = "end"
		}
	default:
		return s, errors.New("unknown fact")
	}
	s.nonce = canary
	return s, nil
}
func (p *handGame) Apply(tx *exec.Tx[handState], seat, key string, a wire.Action) error {
	p.keep(a)
	s := tx.Read()
	p.head(s)
	p.head(tx.Read())
	b := body{Seat: seat}
	switch a.Kind {
	case "panic", "deny":
		if err := tx.Emit(fact("plan", b, seat)); err != nil {
			return err
		}
		p.head(tx.Read())
		if a.Kind == "panic" {
			panic(canary)
		}
		return exec.Reject("ILLEGAL", "kind", wire.Refs{ref})
	case "identity", "retain":
		return tx.Emit(fact(a.Kind, b, seat))
	}
	if a.Kind != s.choice(seat) || len(a.Path) != len(move(seat, "", a.Kind, 0).Action.Path) {
		return exec.Reject("ILLEGAL", "kind", wire.Refs{ref})
	}
	switch a.Kind {
	case "interrupt", "resume":
		if err := tx.Boundary(wire.Stop{Reason: "other-seat", RuleRef: wire.Refs{ref}}); err != nil {
			return err
		}
	case "take", "draft.seal":
		w, err := tx.Join(false)
		if err != nil {
			return err
		}
		p.keep(w)
		if len(w.Eligible()) == 0 {
			n, err := tx.Draw(100, wire.Refs{ref})
			if err != nil {
				return err
			}
			b.Amount = n
		}
	}
	audience := s.Seats.Slice()
	if s.Phase == "all" {
		audience = []string{seat}
	}
	if err := tx.Emit(fact(a.Kind, b, audience...)); err != nil {
		return err
	}
	p.head(tx.Read())
	p.head(tx.Read())
	return nil
}
func (p *handGame) Status(s handState, seat string) (exec.Status, error) {
	p.head(s)
	if p.first.Phase == "" {
		p.first = s
	}
	where := []string{s.Phase}
	if p.reuse {
		p.where = append(p.where[:0], where...)
		where = p.where
		if seat == "A" {
			h, _ := s.Hands.Get("B")
			h.Slice()[0] = 999
			s.Hands = s.Hands.Put("B", h.Set(0, 999))
		}
	}
	st := exec.Status{Where: where, Shared: "table", Terminal: s.Phase == "end"}
	if !p.reuse {
		p.keep(st)
	}
	return st, nil
}
func (p *handGame) Observe(s handState, seat string) (wire.View, error) {
	p.head(s)
	ts := []wire.Track{{ID: "mine", Max: 1000, Value: s.card(seat)}, {ID: "draft", Max: 1000, Value: s.draft(seat)}}
	if p.reuse {
		p.tracks = append(p.tracks[:0], ts...)
		ts = p.tracks
	}
	v := wire.View{Tracks: ts}
	if !p.reuse {
		p.keep(v)
	}
	return v, nil
}
func (p *handGame) Decisions(s handState, seat string) ([]exec.Decision, error) {
	p.head(s)
	d := exec.Decision{Key: "main", Join: "ordered", Context: fmt.Sprint(s.Phase, s.card(seat), s.draft(seat)), Tags: []string{"forced"}, RuleRef: wire.Refs{ref}}
	switch s.Phase {
	case "end":
		return nil, nil
	case "any", "all":
		w, _ := exec.Open(s.Phase, s.Seats.Slice())
		for _, k := range w.Members {
			if s.Sealed.Has(k) {
				w.Sealed = append(w.Sealed, k)
			}
		}
		if !slices.Contains(w.Eligible(), seat) {
			return nil, nil
		}
		d.Join, d.Window = s.Phase, &w
	case "resume":
		if seat != "B" {
			return nil, nil
		}
	default:
		if seat != "A" {
			return nil, nil
		}
	}
	ds := []exec.Decision{d}
	if p.reuse {
		p.ds = append(p.ds[:0], d)
		ds = p.ds
	} else {
		p.keep(ds)
		if d.Window != nil {
			p.keep(d.Window)
		}
	}
	return ds, nil
}
func (p *handGame) Expand(s handState, seat, key, basis string, path wire.Path, cursor *string) (wire.ActionNode, error) {
	p.head(s)
	p.keep(path)
	p.keep(cursor)
	if len(path) > 0 {
		return wire.ActionNode{}, exec.Reject("COMPLETE_PATH", "kind", wire.Refs{ref})
	}
	k := s.choice(seat)
	one := int64(1)
	opts := []wire.Option{{ID: k, Label: k, Path: move(seat, basis, k, 0).Action.Path, Leaf: true}}
	if p.reuse {
		p.node = append(p.node[:0], opts...)
		opts = p.node
	}
	n := wire.ActionNode{Slot: wire.Slot{Name: "kind", Kind: "enum", RuleRef: wire.Refs{ref}}, Options: opts, Completeness: "exact", Total: &one}
	if !p.reuse {
		p.keep(n)
	}
	return n, nil
}
func (p *handGame) Redact(f exec.Fact, seat string) (*wire.VisibleEvent, error) {
	p.keep(f)
	v := wire.VisibleEvent{Kind: f.Kind, Source: "engine", RuleRef: f.RuleRef, Fields: wire.Fields{"seat": seat}}
	if p.reuse {
		if p.event.Fields != nil {
			v.Fields = p.event.Fields
			v.Fields["seat"] = seat
		}
		p.event = v
		return &p.event, nil
	}
	p.keep(&v)
	return &v, nil
}
func (p *handGame) Allow(ns, kind string, fields wire.Fields) bool {
	if p.reuse {
		clear(p.fields)
		p.fields = fields
	} else {
		p.keep(fields)
	}
	return ns == "event" && len(fields) == 1
}
func hands(p *handGame) gate.Adapter {
	v := demo.Factory().Versions
	v.Game = "HANDS"
	return gate.Adapter{Game: plugin.Game{ID: v.Game, Load: func(string) (exec.Factory, error) {
		return game.Bind[handState](p, v, "certified"), nil
	}}, Setups: []wire.Config{{Scenario: "base", Seats: []string{"A", "B"}}, {Scenario: "plus", Seats: []string{"A", "B", "C"}}}}
}
