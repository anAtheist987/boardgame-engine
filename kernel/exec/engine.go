package exec

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

// The canonical frontier remains authoritative. Only proven value types
// also keep its decoded form. Its address never leaves the engine.
type engine[S any] struct {
	game           Provider[S]
	fault          *Fault // diagnostics only, outside every authoritative value
	live           *S
	pins           kernel.Versions
	match, privacy string
	seats          []string
	seed           [32]byte
	head           frontier
	undo           undoPrefix
	views          map[string]projection
	decisions      map[string][]Decision
	shared         map[string]string
	rows           map[string]Progress
	history        archive
	frontierID     string
}

type frontier struct {
	Seq, Floor int64
	Counter    string
	State      json.RawMessage
	Serial     string
	Amended    bool
	Books      map[string]Issuer
	Back       []json.RawMessage
	History    string
}

type batch struct {
	Events   map[string][]wire.VisibleEvent
	Controls map[string][]wire.Control
}

func open[S any](p Provider[S], pins kernel.Versions, privacy, match string, c wire.Config, seed [32]byte, share bool) (Engine, error) {
	config, err := wire.Digest(c)
	pins.Config = config
	if err != nil || !pins.Matches(pins) || !wire.ValidID(match) || !wire.ValidID(c.Scenario) ||
		!kernel.UniqueIDs(c.Seats) || len(c.Seats) == 0 || privacy != "certified" && privacy != "uncertified" || p == nil {
		return nil, errors.New("RULES_PINNED")
	}
	e := &engine[S]{game: p, pins: pins, privacy: privacy, match: match, seats: slices.Clone(c.Seats), seed: seed,
		head: frontier{Counter: "0"}, rows: map[string]Progress{}}
	if share {
		e.live = new(S)
	}
	return e, nil
}

func (e *engine[S]) isolate() { e.live = nil }

func (e *engine[S]) current() S {
	if e.live != nil {
		return *e.live
	}
	return e.load(e.head.State)
}

func (e *engine[S]) Pins() kernel.Versions { return e.pins }
func (e *engine[S]) at(seat string) position {
	return position{e.match, seat, e.rows[seat].Rev(), e.views[seat]}
}
func (e *engine[S]) Ready(seat string, after *wire.Nat) (bool, string) {
	if e.head.Seq == 0 || !slices.Contains(e.seats, seat) {
		return false, "NOT_YOURS"
	}
	p := e.at(seat)
	return e.rows[seat].Ready(after, len(p.Data.View.Prompts) > 0, p.terminal())
}

func (e *engine[S]) Check(r wire.Request) string {
	d, code := e.check(r)
	if code == "PROVIDER_FAULT" {
		e.record(callback{"Decisions", r.Seat}, d.Key, "issued decision missing from active set")
	}
	return code
}

func (e *engine[S]) check(r wire.Request) (Decision, string) {
	if r.Match != e.match || !slices.Contains(e.seats, r.Seat) {
		return Decision{}, "NOT_YOURS"
	}
	if r.Cmd == "new" {
		if e.head.Seq != 0 {
			return Decision{}, "EXISTS"
		}
		config, err := wire.Digest(r.Config)
		if err != nil || config != e.pins.Config || r.Game != e.pins.Game {
			return Decision{}, "RULES_PINNED"
		}
		return Decision{}, ""
	}
	if e.head.Seq == 0 {
		return Decision{}, "NOT_YOURS"
	}
	switch r.Cmd {
	case "view", "log", "wait":
		return Decision{}, ""
	case "expand", "preview", "draft", "commit", "undo":
	default:
		return Decision{}, "UNSUPPORTED"
	}
	if !wire.ValidBasis(r.Basis) {
		return Decision{}, "USAGE"
	}
	id, ver, _ := strings.Cut(r.Basis, "@")
	kind := ""
	if r.Action != nil {
		kind = r.Action.Kind
	}
	if r.Cmd == "undo" {
		kind = "undo"
	}
	if id == "ctl.undo" || id == "ctl.amend" {
		rev, _ := strconv.ParseInt(ver, 10, 64)
		rows := e.rows[r.Seat]
		if rev <= rows.Rev() {
			for _, c := range e.history.controls(rows[rev-1].Offset) {
				if c.Basis != r.Basis {
					continue
				}
				if rev != rows.Rev() {
					return Decision{}, "STALE_BASIS"
				}
				if r.Cmd != "expand" && kind != c.Kind {
					return Decision{}, "USAGE"
				}
				return Decision{Key: id}, ""
			}
		}
		return Decision{}, "NOT_YOURS"
	}
	issued, code := e.head.Books[r.Seat].Lookup(r.Basis)
	if code != "" {
		return Decision{}, code
	}
	if kind == "undo" || kind == "amend" {
		return Decision{}, "USAGE"
	}
	for _, d := range e.decisions[r.Seat] {
		if issued.Key == d.Key {
			return d, ""
		}
	}
	return Decision{Key: issued.Key}, "PROVIDER_FAULT"
}

func failure(code string) Outcome { return Outcome{Result: wire.Failure(code)} }

func refused(at position, r wire.Request, err error) Outcome {
	var d denial
	if !errors.As(err, &d) || !wire.ValidID(d.code) || d.slot != "" && !wire.ValidID(d.slot) ||
		!kernel.ValidRefs(d.refs) || wire.ExitCode(d.code) != wire.ExitRejected {
		return failure("PROVIDER_FAULT")
	}
	out := wire.Failure(d.code)
	if d.code != "UNDO_FLOOR" && d.code != "BAD_CURSOR" && d.code != "UNSUPPORTED" {
		if out.Reject.Code != "INTERNAL" {
			return failure("PROVIDER_FAULT")
		}
		out.Reject = &wire.Reject{Code: d.code, Message: "That choice is unavailable.", RuleRef: slices.Clone(d.refs)}
		if d.slot != "" {
			out.Reject.Slot = &d.slot
		}
	}
	if at.rev > 0 {
		out = at.guide(out)
	}
	return Outcome{Result: out, Durable: r.IsWrite() && r.Cmd != "new"}
}

// Prepare consumes only P requests. Freeze the response before handing it
// to the host. Diagnose Provider panics privately as one fixed wire code.
func (e *engine[S]) Prepare(r wire.Request, confirm func(wire.PreviewData) string) (out Outcome) {
	atCall := callback{"Check", r.Seat}
	var key string
	var why any = "invalid response envelope"
	defer func() {
		if v := recover(); v != nil {
			out = failure("PROVIDER_FAULT")
			e.record(atCall, key, v)
			return
		}
		out.Result = detached(out.Result)
		if r := out.Result.Reject; r != nil && r.Code == "PROVIDER_FAULT" {
			e.record(atCall, key, why)
		}
		if out.Result.ExitCode() == wire.ExitInternal {
			out = Outcome{Result: out.Result}
		}
	}()
	b, err := wire.Canonical(r)
	if err != nil {
		return failure("USAGE")
	}
	r, err = wire.DecodeRequest(b)
	if err != nil {
		return failure(wire.ErrorCode(err))
	}
	d, code := e.check(r)
	key = d.Key
	if code == "PROVIDER_FAULT" {
		atCall.method, why = "Decisions", "issued decision missing from active set"
	}
	if code == "NOT_YOURS" {
		return failure(code)
	}
	at := e.at(r.Seat)
	fail := func(code string) Outcome { return Outcome{Result: at.failure(code)} }
	if code != "" {
		return fail(code)
	}
	done := func(data wire.Data) Outcome { return Outcome{Result: at.success(data)} }
	switch r.Cmd {
	case "view":
		return done(at.Data)
	case "log":
		page, code := e.rows[r.Seat].Page(*r.After, r.Limit, func(i int64) ([]wire.VisibleEvent, error) {
			return e.history.events(i), nil
		})
		if code != "" {
			return fail(code)
		}
		return done(page)
	case "wait":
		ready, code := e.Ready(r.Seat, r.After)
		if code != "" {
			return fail(code)
		}
		return done(wire.WaitData{TimedOut: !ready, View: at.Data.View})
	case "expand":
		atCall.method = "Expand"
		var node wire.ActionNode
		if d.Key == "ctl.undo" {
			node, err = e.undoNode(r)
		} else {
			node, err = e.game.Expand(e.current(), r.Seat, d.Key, r.Basis, r.Path, r.Cursor)
		}
		if err != nil {
			why = err
			return refused(at, r, err)
		}
		return done(wire.ExpandData{Node: node})
	}
	var preview wire.PreviewData
	var trial *candidate[S]
	atCall.method = "Apply"
	if r.Cmd == "new" {
		atCall.method = "Setup"
	}
	if r.Cmd != "new" {
		f, err := e.run(r, d, true, nil)
		if err != nil {
			why = err
			return refused(at, r, err)
		}
		preview = f.visible()
		trial = f
		if r.Cmd == "preview" {
			return done(preview)
		}
		if confirm == nil && d.Key == "ctl.amend" {
			return fail("CONFIRM_REQUIRED")
		}
		if confirm != nil {
			checked := detached(at.success(preview))
			if !checked.OK {
				why = "invalid preview envelope"
				return failure("PROVIDER_FAULT")
			}
			if code := confirm(checked.Data.(wire.PreviewData)); code != "" {
				return fail(code)
			}
		}
	}
	f, err := e.run(r, d, false, trial)
	if err != nil {
		why = err
		return refused(at, r, err)
	}
	if r.Cmd != "new" && !same(preview, f.visible()) {
		why = "visible settlement prefix differs from preview"
		return failure("PROVIDER_FAULT")
	}
	return e.finish(r, f)
}

func canonical(x any) json.RawMessage {
	b, err := wire.Canonical(x)
	if err != nil {
		panic("invalid canonical value")
	}
	return b
}

func same(a, b any) bool { return bytes.Equal(canonical(a), canonical(b)) }

func (e *engine[S]) load(b []byte) S {
	defer (&callback{method: "Decode"}).guard()
	if len(b) == 0 {
		var zero S
		return zero
	}
	s, err := e.game.Decode(slices.Clone(b))
	checked(err)
	return s
}

func (e *engine[S]) save(s S) json.RawMessage {
	defer (&callback{method: "Encode"}).guard()
	b, err := e.game.Encode(s)
	checked(err)
	out, err := freezeJSON(b)
	if err != nil || bytes.Equal(out, []byte("null")) {
		panic("invalid or null encoded state")
	}
	return out
}

func (e *engine[S]) undoNode(r wire.Request) (wire.ActionNode, error) {
	refs := wire.Refs{"BGE:wire#control"}
	if r.Cursor != nil {
		return wire.ActionNode{}, Reject("BAD_CURSOR", "", refs)
	}
	rows := e.rows[r.Seat]
	hi := rows.Rev() - 1
	lo := hi - int64(len(e.head.Back)) + 1
	total, step := hi-lo+1, int64(1)
	if len(r.Path) == 0 {
		if total <= 32 {
			node := wire.ActionNode{Slot: wire.Slot{Name: "kind", Kind: "enum", RuleRef: refs}, Total: &total, Completeness: "exact"}
			for to := lo; to <= hi; to++ {
				id := strconv.FormatInt(to, 10)
				node.Options = append(node.Options, wire.Option{ID: "undo." + id, Label: "Undo to " + id, Leaf: true,
					Path: wire.Path{{Name: "kind", IDs: []string{"undo"}}, {Name: "to", Number: &to}}})
			}
			return node, nil
		}
		return wire.ActionNode{Slot: wire.Slot{Name: "kind", Kind: "enum", RuleRef: refs}, Total: &step, Completeness: "exact",
			Options: []wire.Option{{ID: "undo", Label: "Undo", Path: wire.Path{{Name: "kind", IDs: []string{"undo"}}}}}}, nil
	}
	if len(r.Path) != 1 || r.Path[0].IDs[0] != "undo" {
		return wire.ActionNode{}, Reject("UNDO_FLOOR", "to", refs)
	}
	return wire.ActionNode{Slot: wire.Slot{Name: "to", Kind: "int", RuleRef: refs, Min: &lo, Max: &hi, Step: &step}, Total: &total, Completeness: "ranged"}, nil
}
