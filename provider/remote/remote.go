// Package remote adapts a private stdio child to an ordinary rules.Factory.
package remote

import (
	"bytes"
	"encoding/json"
	"slices"
	"time"

	rules "bge.invalid/engine/game"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/provider/proto"
	"bge.invalid/engine/wire"
)

// Spec pins a trusted executable and registration. Versions.Config must
// be empty. Timeout bounds each Provider call, including all nested work.
type Spec struct {
	Command  string
	Args     []string
	Versions rules.Versions
	Privacy  string
	Timeout  time.Duration
}

// Open retains a child for the lifetime of the factory and its engines.
// Hosts with a bounded lifetime should use OpenManaged for explicit shutdown.
func Open(spec Spec) (rules.Factory, error) {
	f, _, err := OpenManaged(spec)
	return f, err
}

// OpenManaged returns an idempotent shutdown function shared by all matches.
func OpenManaged(spec Spec) (f rules.Factory, closeChild func() error, err error) {
	return openManaged(spec, binding{})
}

func openManaged(spec Spec, bind binding) (f rules.Factory, closeChild func() error, err error) {
	if spec.Timeout == 0 {
		spec.Timeout = 30 * time.Second
	}
	spec.Args = slices.Clone(spec.Args)
	s := newSession(spec)
	defer func() {
		if recover() != nil {
			f = rules.Factory{}
			closeChild = nil
			err = proto.ErrProtocol
		}
	}()
	var info proto.Info
	s.run(func(p *process) { info = p.info })
	f = rules.Factory{Versions: info.Versions, Privacy: info.Privacy, Open: func(match string, c wire.Config, seed [32]byte) (exec.Engine, error) {
		g := &game{s: s}
		e, err := exec.Bind[json.RawMessage](bind.provider(g), info.Versions, info.Privacy).Open(match, c, seed)
		if err != nil {
			return nil, err
		}
		base, ok := e.(boundEngine)
		if !ok {
			return nil, proto.ErrProtocol
		}
		return &engine{boundEngine: base, game: g}, nil
	}}
	return f, s.close, nil
}

// Each match has its own adapter protected by the kernel's match lock.
// Only synchronous re-entry from this match's Emit may bypass the shared
// lock. Other matches always acquire it, even for replay Reduce calls.
type game struct {
	s        *session
	emitting *process
	used     *process
}

// The kernel can reject a syntactically valid result after exchange returns
// (for example an unapproved projection or a divergent replay). Retire only
// the child that supplied the result, never another match's replacement.
type engine struct {
	boundEngine
	game *game
}

func (g *game) finish(failed bool) {
	p := g.used
	g.used = nil
	if !failed || p == nil {
		return
	}
	g.s.mu.Lock()
	defer g.s.mu.Unlock()
	if g.s.child == p {
		g.s.reap()
	}
}

func (e *engine) Prepare(r wire.Request, confirm func(wire.PreviewData) string) exec.Outcome {
	e.game.used = nil // Only charge this call, never a preceding inspection.
	o := e.boundEngine.Prepare(r, confirm)
	e.game.finish(o.Result.Reject != nil && o.Result.Reject.Code == "PROVIDER_FAULT")
	return o
}
func (e *engine) Replay(r wire.Request, result wire.Response, step *exec.Step) error {
	e.game.used = nil
	err := e.boundEngine.Replay(r, result, step)
	e.game.finish(err != nil)
	return err
}
func (e *engine) Restore(payload []byte, at exec.Step) error {
	e.game.used = nil
	err := e.boundEngine.Restore(payload, at)
	e.game.finish(err != nil)
	return err
}

func must(err error) {
	if err != nil {
		panic(proto.ErrProtocol)
	}
}
func encode(x any) json.RawMessage {
	b, err := wire.Canonical(x)
	must(err)
	return b
}

func (p *process) exchange(op string, args, ret any, callback func(proto.Message) error) error {
	p.id++
	id := p.id
	must(p.conn.Write(proto.Message{ID: id, Op: op, Args: encode(args)}))
	var stop error
	for {
		m, err := p.conn.Read()
		must(err)
		if stop != nil {
			if m.ID != id || !m.Stopped {
				panic(proto.ErrProtocol)
			}
			return stop // preserve the kernel's original private boundary error
		}
		if m.Call != "" && callback != nil && m.Parent == id && m.CB == p.cb+1 {
			p.cb++
			stop = callback(m)
			continue
		}
		if m.ID != id || m.OK == nil {
			panic(proto.ErrProtocol)
		}
		if !*m.OK {
			if r := m.Reject; r != nil && (op == "setup" || op == "apply" || op == "expand") {
				return exec.Reject(r.Code, r.Slot, r.RuleRef)
			}
			panic(proto.ErrProtocol)
		}
		must(proto.Decode(m.Ret, ret))
		if v, ok := ret.(*proto.State); ok && (!proto.ValidState(v.State) || bytes.Equal(v.State, []byte("null"))) {
			panic(proto.ErrProtocol)
		}
		return nil
	}
}

func (g *game) invoke(op string, args, ret any, tx *exec.Tx[json.RawMessage]) (err error) {
	if g.emitting != nil {
		return g.emitting.exchange(op, args, ret, nil)
	}
	g.s.run(func(p *process) {
		g.used = p
		var cb func(proto.Message) error
		if tx != nil {
			cb = func(m proto.Message) error {
				var result any = proto.Empty{}
				var stop error
				switch m.Call {
				case "read":
					must(proto.Decode(m.Args, &proto.Empty{}))
					result = proto.State{State: state(tx.Read())}
				case "emit":
					var a proto.Emit
					must(proto.Decode(m.Args, &a))
					g.emitting = p
					defer func() { g.emitting = nil }()
					must(tx.Emit(a.Fact))
				case "draw":
					var a proto.Draw
					must(proto.Decode(m.Args, &a))
					n, e := tx.Draw(a.Bound, a.RuleRef)
					result, stop = proto.Drawn{Value: n}, e
				case "boundary":
					var b wire.Stop
					must(proto.Decode(m.Args, &b))
					stop = tx.Boundary(b)
				case "join":
					var a proto.Join
					must(proto.Decode(m.Args, &a))
					result, stop = tx.Join(a.Pass)
				default:
					panic(proto.ErrProtocol)
				}
				reply := proto.Message{CB: m.CB, OK: proto.Bool(stop == nil), Stop: stop != nil}
				if stop == nil {
					reply.Ret = encode(result)
				}
				must(p.conn.Write(reply))
				return stop
			}
		}
		err = p.exchange(op, args, ret, cb)
	})
	return err
}

func state(s json.RawMessage) json.RawMessage {
	if s == nil {
		return json.RawMessage("null")
	}
	return s
}
func (g *game) Setup(t *exec.Tx[json.RawMessage], c wire.Config) error {
	return g.invoke("setup", proto.Setup{Config: c}, &proto.Empty{}, t)
}
func (g *game) Apply(t *exec.Tx[json.RawMessage], seat, key string, a wire.Action) error {
	return g.invoke("apply", proto.Apply{Seat: seat, Key: key, Action: a}, &proto.Empty{}, t)
}
func (g *game) Reduce(s json.RawMessage, f exec.Fact) (json.RawMessage, error) {
	var r proto.State
	err := g.invoke("reduce", proto.Reduce{State: state(s), Fact: f}, &r, nil)
	return r.State, err
}
func (g *game) Decisions(s json.RawMessage, seat string) ([]exec.Decision, error) {
	var r proto.Decisions
	err := g.invoke("decisions", proto.ForSeat{State: s, Seat: seat}, &r, nil)
	return r.Decisions, err
}
func (g *game) Expand(s json.RawMessage, seat, key, basis string, path wire.Path, cursor *string) (wire.ActionNode, error) {
	var r wire.ActionNode
	err := g.invoke("expand", proto.Expand{State: s, Seat: seat, Key: key, Basis: basis, Path: path, Cursor: cursor}, &r, nil)
	return r, err
}
func (g *game) Redact(f exec.Fact, seat string) (*wire.VisibleEvent, error) {
	var r proto.Event
	err := g.invoke("redact", proto.Redact{Fact: f, Seat: seat}, &r, nil)
	return r.Event, err
}
func (g *game) Allow(ns, kind string, fields wire.Fields) bool {
	var r proto.Allowed
	must(g.invoke("allow", proto.Allow{Namespace: ns, Kind: kind, Fields: fields}, &r, nil))
	return r.Allowed
}
func (g *game) Observe(s json.RawMessage, seat string) (wire.View, error) {
	var r wire.View
	err := g.invoke("observe", proto.ForSeat{State: s, Seat: seat}, &r, nil)
	return r, err
}
func (g *game) Status(s json.RawMessage, seat string) (exec.Status, error) {
	var r exec.Status
	err := g.invoke("status", proto.ForSeat{State: s, Seat: seat}, &r, nil)
	return r, err
}
func (g *game) Encode(s json.RawMessage) ([]byte, error) {
	if !proto.ValidState(s) {
		return nil, proto.ErrProtocol
	}
	return slices.Clone(s), nil
}
func (g *game) Decode(b []byte) (json.RawMessage, error) {
	return g.Encode(b)
}
