// Package serve hosts one deterministic Go provider on a private stream.
package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"

	"bge.invalid/engine/game"
	"bge.invalid/engine/provider/proto"
	"bge.invalid/engine/wire"
)

type Info = proto.Info

type server[S any] struct {
	p       game.Provider[S]
	c       *proto.Conn
	id, cb  int64
	active  *callbacks[S]
	invalid bool
}

func Serve[S any](p game.Provider[S], info Info, in io.Reader, out io.Writer) (err error) {
	defer func() {
		if recover() != nil {
			err = proto.ErrProtocol
		}
	}()
	if !info.Valid() {
		return proto.ErrProtocol
	}
	s := server[S]{p: p, c: proto.New(in, out)}
	for {
		m, err := s.c.Read()
		check(err)
		s.request(m)
		switch {
		case m.ID == 1:
			if m.Op != "hello" {
				return proto.ErrProtocol
			}
			unpack[proto.Empty](m.Args)
			s.reply(m.ID, info, nil)
		case m.Op == "bye":
			unpack[proto.Empty](m.Args)
			s.reply(m.ID, proto.Empty{}, nil)
			return nil
		default:
			s.dispatch(m)
		}
	}
}

func check(err error) {
	if err != nil {
		panic(proto.ErrProtocol)
	}
}
func unpack[T any](raw []byte) T {
	var v T
	check(proto.Decode(raw, &v))
	return v
}
func pack(x any) json.RawMessage {
	b, err := wire.Canonical(x)
	check(err)
	return b
}

func (s *server[S]) request(m proto.Message) {
	s.id++
	if m.Op == "" || m.ID != s.id {
		panic(proto.ErrProtocol)
	}
}
func (s *server[S]) write(m proto.Message) {
	if s.invalid {
		panic(proto.ErrProtocol)
	}
	check(s.c.Write(m))
}
func (s *server[S]) reply(id int64, v any, err error) {
	m := proto.Message{ID: id, OK: proto.Bool(err == nil)}
	if err == nil {
		m.Ret = pack(v)
	} else if m.Reject = denial(err); m.Reject == nil {
		m.Fault = "provider error"
	}
	s.write(m)
}

func (s *server[S]) state(b json.RawMessage, zero bool) S {
	if zero && string(b) == "null" {
		var z S
		return z
	}
	if !proto.ValidState(b) || string(b) == "null" {
		panic(proto.ErrProtocol)
	}
	v, err := s.p.Decode(b)
	check(err)
	return v
}

func (s *server[S]) dispatch(m proto.Message) {
	switch m.Op {
	case "setup", "apply":
		t := callbacks[S]{server: s, parent: m.ID}
		err := t.run(m)
		if t.failed || s.invalid {
			panic(proto.ErrProtocol)
		}
		if t.stop != nil {
			if !errors.Is(err, t.stop) {
				panic(proto.ErrProtocol)
			}
			s.write(proto.Message{ID: m.ID, OK: proto.Bool(false), Stopped: true})
			return
		}
		s.reply(m.ID, proto.Empty{}, err)
	case "reduce":
		s.reduce(m.ID, unpack[proto.Reduce](m.Args))
	case "redact":
		s.redact(m.ID, unpack[proto.Redact](m.Args))
	case "allow":
		a := unpack[proto.Allow](m.Args)
		before := pack(a.Fields)
		allowed := s.p.Allow(a.Namespace, a.Kind, a.Fields)
		if !bytes.Equal(before, pack(a.Fields)) {
			panic(proto.ErrProtocol)
		}
		s.reply(m.ID, proto.Allowed{Allowed: allowed}, nil)
	case "expand":
		a := unpack[proto.Expand](m.Args)
		v, err := s.p.Expand(s.state(a.State, false), a.Seat, a.Key, a.Basis, a.Path, a.Cursor)
		s.reply(m.ID, v, err)
	case "decisions", "observe", "status":
		a := unpack[proto.ForSeat](m.Args)
		v := s.state(a.State, false)
		switch m.Op {
		case "decisions":
			ds, err := s.p.Decisions(v, a.Seat)
			check(err)
			s.reply(m.ID, proto.Decisions{Decisions: ds}, nil)
		case "observe":
			view, err := s.p.Observe(v, a.Seat)
			check(err)
			s.reply(m.ID, view, nil)
		case "status":
			status, err := s.p.Status(v, a.Seat)
			check(err)
			s.reply(m.ID, status, nil)
		}
	default:
		panic(proto.ErrProtocol)
	}
}

func (s *server[S]) reduce(id int64, a proto.Reduce) json.RawMessage {
	before := pack(a.Fact)
	v, err := s.p.Reduce(s.state(a.State, true), a.Fact)
	check(err)
	if !bytes.Equal(before, pack(a.Fact)) {
		panic(proto.ErrProtocol)
	}
	b, err := s.p.Encode(v)
	check(err)
	if !proto.ValidState(b) || string(b) == "null" {
		panic(proto.ErrProtocol)
	}
	s.reply(id, proto.State{State: b}, nil)
	return b
}

func (s *server[S]) redact(id int64, a proto.Redact) *wire.VisibleEvent {
	before := pack(a.Fact)
	event, err := s.p.Redact(a.Fact, a.Seat)
	check(err)
	if !bytes.Equal(before, pack(a.Fact)) {
		panic(proto.ErrProtocol)
	}
	s.reply(id, proto.Event{Event: event}, nil)
	return event
}

type callbacks[S any] struct {
	*server[S]
	parent int64
	stop   error
	failed bool
	// Apply deliberately has no preview flag. Track which traversals of
	// all emits in this call are still consistent with the engine.
	actor               string
	preview, settlement bool
	// Unknown until the first read or emit of apply. Never accept a
	// different state between two callbacks without an intervening fold.
	expected json.RawMessage
}

// Revoke even copied transactions on return or panic, before examining
// provider errors (whose Is, As or Unwrap methods can run provider code).
func (t *callbacks[S]) run(m proto.Message) error {
	t.active = t
	defer func() { t.active = nil }()
	t.preview, t.settlement = true, true
	if m.Op == "setup" {
		t.expected = json.RawMessage("null")
		return t.p.Setup(transaction(t), unpack[proto.Setup](m.Args).Config)
	}
	a := unpack[proto.Apply](m.Args)
	t.actor = a.Seat
	return t.p.Apply(transaction(t), a.Seat, a.Key, a.Action)
}

func (t *callbacks[S]) call(name string, args, ret any) error {
	// Check before allocating an ID or touching the stream. A retained Tx
	// must not borrow the current transaction's authority, even if the
	// provider catches the panic.
	if t.active != t || t.failed || t.stop != nil || t.invalid {
		t.invalid = true
		t.failed = true
		panic(proto.ErrProtocol)
	}
	t.failed = true // sticky even if game code recovers a protocol panic
	t.cb++
	t.write(proto.Message{CB: t.cb, Parent: t.parent, Call: name, Args: pack(args)})
	m, err := t.c.Read()
	check(err)
	if name == "emit" {
		m = t.nested(m, args.(proto.Emit).Fact)
	}
	if m.CB != t.cb || m.OK == nil {
		panic(proto.ErrProtocol)
	}
	if m.Stop {
		if !t.preview || name != "draw" && name != "boundary" && name != "join" {
			panic(proto.ErrProtocol)
		}
		t.stop = errors.New("preview stopped")
	} else {
		check(proto.Decode(m.Ret, ret))
		if name == "draw" || name == "boundary" {
			t.preview = false
		}
	}
	if !t.preview && !t.settlement {
		panic(proto.ErrProtocol)
	}
	t.failed = false
	return t.stop
}

// During Emit the executor folds exactly the emitted fact, then visits
// every audience member in order, or just the actor in preview.
func (t *callbacks[S]) nested(m proto.Message, f game.Fact) proto.Message {
	f.Audience = slices.Clone(f.Audience)
	slices.Sort(f.Audience)
	expected := pack(f)
	fold := unpack[proto.Reduce](m.Args)
	if m.Op != "reduce" || !bytes.Equal(pack(fold.Fact), expected) ||
		!t.matches(fold.State) {
		panic(proto.ErrProtocol)
	}
	t.request(m)
	t.expected = slices.Clone(t.reduce(m.ID, fold))
	var preview []string
	if t.actor == "" { // Setup has no acting seat.
		preview = f.Audience
	} else if slices.Contains(f.Audience, t.actor) {
		preview = []string{t.actor}
	}
	for i := 0; ; i++ {
		m, err := t.c.Read()
		check(err)
		if m.Op == "" {
			t.settlement = t.settlement && i == len(f.Audience)
			t.preview = t.preview && i == len(preview)
			return m
		}
		t.request(m)
		if m.Op != "redact" {
			panic(proto.ErrProtocol)
		}
		a := unpack[proto.Redact](m.Args)
		t.settlement = t.settlement && i < len(f.Audience) && f.Audience[i] == a.Seat
		t.preview = t.preview && i < len(preview) && preview[i] == a.Seat
		if !t.settlement && !t.preview || !bytes.Equal(expected, pack(a.Fact)) {
			panic(proto.ErrProtocol)
		}
		event := t.redact(m.ID, a)
		if event != nil {
			m, err = t.c.Read()
			check(err)
			t.request(m)
			if m.Op != "allow" || !bytes.Equal(pack(unpack[proto.Allow](m.Args)), pack(proto.Allow{Namespace: "event", Kind: event.Kind, Fields: event.Fields})) {
				panic(proto.ErrProtocol)
			}
			t.dispatch(m)
		}
	}
}

func (t *callbacks[S]) matches(b json.RawMessage) bool {
	if t.expected == nil {
		return string(b) != "null"
	}
	return bytes.Equal(t.expected, b)
}

func (t *callbacks[S]) read() S {
	var r proto.State
	check(t.call("read", proto.Empty{}, &r))
	t.failed = true
	if !t.matches(r.State) {
		panic(proto.ErrProtocol)
	}
	t.expected = slices.Clone(r.State)
	v := t.state(r.State, true)
	t.failed = false
	return v
}
func (t *callbacks[S]) emit(f game.Fact) error {
	return t.call("emit", proto.Emit{Fact: f}, &proto.Empty{})
}
func (t *callbacks[S]) draw(n wire.Pos, refs wire.Refs) (wire.Nat, error) {
	var r proto.Drawn
	err := t.call("draw", proto.Draw{Bound: n, RuleRef: refs}, &r)
	if err == nil && (r.Value < 0 || r.Value >= n) {
		t.failed = true
		panic(proto.ErrProtocol)
	}
	return r.Value, err
}
func (t *callbacks[S]) boundary(b wire.Stop) error { return t.call("boundary", b, &proto.Empty{}) }
func (t *callbacks[S]) join(pass bool) (game.Window, error) {
	var w game.Window
	err := t.call("join", proto.Join{Pass: pass}, &w)
	return w, err
}
