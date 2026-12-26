package exec

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

// An internal invariant failure aborts the isolated candidate. All public
// invocation and recovery entry points turn it into a fixed safe error.
func require(ok bool, check string) {
	if !ok {
		panic(check)
	}
}

type stopped struct{}

func (stopped) Error() string { return "preview boundary" }

type evidence struct {
	Active  map[string][]Decision
	Stops   []wire.Stop
	Answer  *Window
	Amended bool
}

type candidate[S any] struct {
	*engine[S]
	state      S
	normalized *S
	snapshot   json.RawMessage
	// A settlement can reuse frozen bytes only while the private fact
	// prefix is identical. Both passes still run Apply, Reduce and Redact.
	trial                              *candidate[S]
	snapshots                          []json.RawMessage
	actor                              string
	d                                  Decision
	preview, edit, collecting, control bool
	rng                                kernel.RNG
	draws                              []kernel.Attempt
	facts                              []Fact
	proof                              evidence
	prefix                             int
	batches                            map[string][]wire.VisibleEvent
}

func (e *engine[S]) start(r wire.Request, d Decision, preview bool) *candidate[S] {
	counter, err := strconv.ParseUint(e.head.Counter, 10, 64)
	require(err == nil, "invalid frontier counter")
	edit := r.Action != nil && (r.Action.Kind == "draft.add" || r.Action.Kind == "draft.remove")
	return &candidate[S]{engine: e, state: e.current(), snapshot: e.head.State, normalized: e.live, actor: r.Seat, d: d, preview: preview,
		edit: edit, collecting: d.Join == "all", control: d.Key == "ctl.undo" || d.Key == "ctl.amend",
		rng: kernel.NewRNG(e.seed, counter), batches: map[string][]wire.VisibleEvent{}}
}

// frozen normalizes a generation once. Never replace state with its decode:
// the next Reduce must see even the fields omitted by Encode.
func (c *candidate[S]) frozen() json.RawMessage {
	if c.snapshot == nil {
		c.snapshot = c.save(c.state)
		if c.preview {
			c.snapshots[len(c.facts)-1] = c.snapshot
		}
	}
	return c.snapshot
}

func (c *candidate[S]) read() S {
	require(c.running(), "Read after preview stop")
	if c.head.Seq == 0 && len(c.facts) == 0 {
		var zero S
		return zero
	}
	if c.live == nil {
		return c.load(c.frozen()) // Decode always gets a detached buffer.
	}
	if c.normalized == nil {
		s := c.load(c.frozen())
		c.normalized = &s
	}
	return *c.normalized
}

func (c *candidate[S]) visible() wire.PreviewData {
	p := wire.PreviewData{Events: c.batches[c.actor], Irreversible: c.control}
	if len(c.proof.Stops) > 0 {
		p.Stop = &c.proof.Stops[0]
		p.Events = p.Events[:c.prefix]
		p.Irreversible = true
	}
	return p
}

func (c *candidate[S]) running() bool { return !c.preview || len(c.proof.Stops) == 0 }

// Matches toolkit/secret.Boundary without importing any rule helpers.
func (c *candidate[S]) boundary(b wire.Stop) error {
	require(c.running() && !c.collecting && kernel.ValidRefs(b.RuleRef) &&
		(b.Reason == "random" || b.Reason == "hidden" || b.Reason == "other-seat"), "invalid boundary or repeated preview stop")
	c.trial = nil // No preview of a draw, disclosure or handoff suffix.
	if len(c.proof.Stops) == 0 {
		c.prefix = len(c.batches[c.actor])
	}
	c.proof.Stops = append(c.proof.Stops, wire.Stop{Reason: b.Reason, RuleRef: slices.Clone(b.RuleRef)})
	if c.preview {
		return stopped{}
	}
	return nil
}

// Only Emit advances state. From one head, deterministic Reduce over the
// same frozen inputs gives the same state by induction. Visible events
// alone cannot establish this. Even nil and empty audiences can differ.
func sameFact(a, b Fact) bool {
	return a.Kind == b.Kind && a.Ver == b.Ver && (a.Audience == nil) == (b.Audience == nil) &&
		slices.Equal(a.RuleRef, b.RuleRef) && slices.Equal(a.Audience, b.Audience) && bytes.Equal(a.Body, b.Body)
}

func (c *candidate[S]) draw(n wire.Pos, refs wire.Refs) (wire.Nat, error) {
	require(n >= 1 && n <= wire.MaxInt, "invalid draw bound")
	if err := c.boundary(wire.Stop{Reason: "random", RuleRef: refs}); err != nil {
		return 0, err
	}
	v, trace, err := c.rng.Draw(n, refs)
	checked(err)
	c.draws = append(c.draws, trace...)
	return v, nil
}

func (c *candidate[S]) join(pass bool) (Window, error) {
	require(c.running() && !c.edit && c.proof.Answer == nil && c.d.Window != nil, "invalid or duplicate Join")
	if c.d.Join == "all" {
		// Never inspect readiness, even for the last seal, before this stop.
		require(!pass, "pass during independent seal")
		c.collecting = false
		if err := c.boundary(wire.Stop{Reason: "other-seat", RuleRef: c.d.RuleRef}); err != nil {
			return Window{}, err
		}
	}
	next, err := c.d.Window.Answer(c.actor, pass)
	checked(err)
	c.proof.Answer = &next
	c.collecting = next.Join == "all" && len(next.Eligible()) != 0
	return cloneWindow(next), nil
}

func cloneWindow(w Window) Window {
	w.Passed = slices.Clone(w.Passed)
	w.Members = slices.Clone(w.Members)
	w.Sealed = slices.Clone(w.Sealed)
	return w
}

func (c *candidate[S]) emit(f Fact) error {
	at := callback{"Apply", c.actor}
	if c.head.Seq == 0 {
		at.method = "Setup"
	}
	defer at.guard()
	require(c.running() && wire.ValidID(f.Kind) && f.Kind != "kernel.undo" && f.Ver > 0 && f.Ver <= wire.MaxInt &&
		kernel.ValidRefs(f.RuleRef) && kernel.UniqueIDs(f.Audience), "Emit after stop or invalid fact header")
	body, err := freezeJSON(f.Body)
	require(err == nil && len(body) > 0 && body[0] == '{', "fact body must be a JSON object")
	f.Body = body
	f.RuleRef = slices.Clone(f.RuleRef)
	f.Audience = slices.Clone(f.Audience)
	slices.Sort(f.Audience)
	for _, s := range f.Audience {
		require(slices.Contains(c.seats, s), "fact audience outside roster")
	}
	// Reduce and redact at emission. Give each callback its own buffers.
	// Retained arguments must never change another seat or the journal.
	detach := func() Fact {
		input := f
		input.RuleRef = slices.Clone(f.RuleRef)
		input.Audience = slices.Clone(f.Audience)
		input.Body = slices.Clone(f.Body)
		return input
	}
	unchanged := func(input Fact) bool {
		return bytes.Equal(input.Body, f.Body) && slices.Equal(input.RuleRef, f.RuleRef) && slices.Equal(input.Audience, f.Audience)
	}
	if !plainCanonical(f.Body) {
		canonical(f) // Preserve the full codec's nesting limit on the enclosing fact.
	}
	input := detach()
	at.method = "Reduce"
	state, err := c.game.Reduce(c.state, input)
	checked(err)
	require(unchanged(input), "Reduce mutated fact input")
	c.state = state
	c.normalized = nil
	c.snapshot = nil
	if c.preview {
		c.snapshots = append(c.snapshots, nil)
	} else if p := c.trial; p != nil {
		i := len(c.facts)
		if i >= len(p.facts) || !sameFact(f, p.facts[i]) {
			c.trial = nil // A later equal fact cannot repair a changed prefix.
		} else {
			c.snapshot = p.snapshots[i]
			if i+1 == len(p.facts) {
				c.normalized = p.normalized // Only ever set for proven states.
			}
		}
	}
	for _, s := range f.Audience {
		if c.preview && s != c.actor {
			continue
		}
		input := detach()
		at = callback{"Redact", s}
		v, err := c.game.Redact(input, s)
		checked(err)
		require(unchanged(input), "Redact mutated fact input")
		if v == nil {
			continue
		}
		event := kernel.CloneEvent(*v)
		require(validEvent(event, c.allow) && unchanged(input) && (!c.collecting || s == c.actor), "invalid event or independent collection disclosure")
		c.batches[s] = append(c.batches[s], event)
	}
	c.facts = append(c.facts, f)
	return nil
}

func (c *candidate[S]) undo(to int64) error {
	row, ok := c.rows[c.actor].Target(to, c.head.Floor)
	refs := wire.Refs{"BGE:wire#control"}
	i := row.Seq - c.head.Seq + int64(len(c.head.Back))
	if !ok || i < 0 || i >= int64(len(c.head.Back)) {
		return Reject("UNDO_FLOOR", "to", refs)
	}
	// Undo selects an already frozen frontier. There is no subsequent Reduce.
	c.snapshot, c.normalized = c.head.Back[i], nil
	c.facts = []Fact{{Kind: "kernel.undo", Ver: 1, RuleRef: refs, Body: canonical(struct {
		To int64 `json:"to"`
	}{to})}}
	c.batches[c.actor] = []wire.VisibleEvent{notice("undone")}
	return nil
}

func (e *engine[S]) run(r wire.Request, d Decision, preview bool, trial *candidate[S]) (*candidate[S], error) {
	c := e.start(r, d, preview)
	c.trial = trial
	tx := &Tx[S]{read: c.read, emit: c.emit, draw: c.draw, boundary: func(stop wire.Stop) error {
		// Every random boundary must have a matching private draw trace.
		require(stop.Reason != "random", "random boundary requires Draw")
		return c.boundary(stop)
	}, join: c.join}
	var err error
	switch {
	case r.Cmd == "new":
		cfg := *r.Config
		cfg.Seats = slices.Clone(cfg.Seats)
		err = e.game.Setup(tx, cfg)
	case r.Cmd == "undo":
		err = c.undo(*r.To)
	case d.Key == "ctl.undo":
		err = c.undo(*r.Action.Path[1].Number)
	default:
		// Do not share path slices between speculative and settling calls.
		var action wire.Action
		require(json.Unmarshal(canonical(r.Action), &action) == nil, "invalid action clone")
		err = e.game.Apply(tx, r.Seat, d.Key, action)
	}
	if !c.running() {
		if !errors.Is(err, stopped{}) {
			checked(err)
			panic("provider swallowed preview stop")
		}
		return c, nil
	}
	if err != nil {
		// A rule denial must already have occurred in the public/own
		// prefix. Never persist or relay a settlement-only denial.
		if !preview && (r.Cmd != "new" || len(c.proof.Stops) > 0) {
			panic(err) // Keep the original error private, including a late denial.
		}
		return nil, err
	}
	require(len(c.facts) > 0, "provider returned success without emitting facts")
	require(c.edit || d.Window == nil || c.proof.Answer != nil, "window action missing Join")
	if c.preview {
		// Validate the same deterministic endpoint without consuming IDs.
		_, c.normalized = c.inspect(c.frozen())
	}
	return c, nil
}
