// Package play walks the client protocol without access to title state.
package play

import (
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/wire"
)

// Event is transient operator-side evidence. Step is private, never a reply.
type Event struct {
	Role     string
	Request  wire.Request
	Response wire.Response
	Step     *exec.Step
	fault    string
}

// FaultLabel is only for the private evidence writer.
func (e Event) FaultLabel() string { return e.fault }

type Options struct {
	Audit   bool // visit every discrete continuation and replay page requests
	Observe func(Event)
	// Call overrides the default in-process session for a client run.
	Call func(wire.Request) wire.Response
}
type Result struct {
	Reason    string
	Decisions int
	Coverage  map[string]int
}

func Seed(n uint64) [32]byte { return sha256.Sum256([]byte(fmt.Sprintf("gate-v1/%d", n))) }

type walker struct {
	Result
	opts           Options
	seats          []string
	rng            *rand.Rand
	breadth, limit int
	match          string
	engine         exec.Engine
	seen           map[[2]string]Event
}

func Run(a gate.Adapter, setup int, n uint64, o Options) (result Result) {
	w := &walker{Result: Result{Coverage: map[string]int{}}, opts: o, match: "g", seen: map[[2]string]Event{}, rng: rand.New(rand.NewChaCha8(Seed(n))), limit: a.Limits.Decisions, breadth: a.Limits.Breadth}
	defer func() {
		if recover() != nil {
			w.Reason = "panic"
		}
		result = w.Result
	}()
	if w.limit <= 0 {
		w.limit = 128
	}
	w.limit = min(w.limit, gate.MaxDecisions)
	if w.breadth <= 0 {
		w.breadth = 1024
	}
	creator, err := a.Creator(setup)
	if err != nil || a.Game.Load == nil {
		return w.stop("setup")
	}
	c := a.Setups[setup]
	w.seats = c.Seats
	var tape []wire.Request
	if a.Script != nil {
		tape = a.Script(setup)
	}
	if tape != nil {
		if len(tape) == 0 || tape[0].Cmd != "new" {
			return w.stop("tape")
		}
		w.match = tape[0].Match
	}
	factory, err := a.Factory()
	if err != nil {
		return w.stop("open")
	}
	if o.Call == nil {
		var err error
		w.engine, err = factory.Open(w.match, c, Seed(n))
		if err != nil {
			return w.stop("open")
		}
	}
	create := wire.Request{V: 1, Match: w.match, Seat: creator, Cmd: "new", Game: factory.Versions.Game, Config: &c, CommandID: w.id()}
	if tape != nil {
		create = tape[0]
		tape = tape[1:]
	}
	if !w.send("new", create).OK {
		return w.stop("new")
	}
	for {
		var ready, undo []turn
		terminal := true
		for _, seat := range w.seats {
			v := w.send("view", w.req("view", seat, ""))
			data, ok := v.Data.(wire.ViewData)
			if !ok {
				return w.stop("view")
			}
			terminal = terminal && slices.Equal(v.Now.Where, []string{"terminal"})
			for _, p := range data.View.Prompts {
				if p.Seat != seat {
					return w.stop("authority")
				}
				ready = append(ready, turn{seat, kernel.Basis(p), p.Join})
			}
			for _, ctl := range data.Controls {
				if ctl.Kind == "undo" {
					undo = append(undo, turn{seat, ctl.Basis, "control"})
				}
			}
		}
		if len(tape) > 0 {
			r := tape[0]
			tape = tape[1:]
			if r.IsWrite() && w.Decisions >= w.limit {
				return w.stop("decision-limit")
			}
			if !w.send("script", r).OK {
				return w.stop("script")
			}
			if r.IsWrite() {
				w.Decisions++
			}
			continue
		}
		if terminal && len(ready) == 0 {
			return w.stop("terminal")
		}
		if tape != nil {
			return w.stop("tape-exhausted")
		}
		if len(ready) == 0 {
			return w.stop("no-prompt")
		}
		if w.Decisions >= w.limit {
			return w.stop("decision-limit")
		}
		// Choose a seat uniformly first, even when it owns multiple prompts.
		var active []string
		for _, t := range ready {
			if !slices.Contains(active, t.seat) {
				active = append(active, t.seat)
			}
		}
		seat := active[w.rng.IntN(len(active))]
		choices := slices.DeleteFunc(slices.Clone(ready), func(t turn) bool { return t.seat != seat })
		t := choices[w.rng.IntN(len(choices))]
		if len(undo) > 0 && w.rng.IntN(4) == 0 {
			t = undo[w.rng.IntN(len(undo))]
		}
		if !w.act(t, append(ready, undo...)) {
			return w.Result
		}
	}
}

type turn struct{ seat, basis, join string }

func (w *walker) stop(reason string) Result { w.Reason = reason; return w.Result }
func (w *walker) fail(reason string) bool {
	if w.Reason == "" {
		w.Reason = reason
	}
	return false
}
func (w *walker) req(cmd, seat, basis string) wire.Request {
	return wire.Request{V: 1, Cmd: cmd, Match: w.match, Seat: seat, Basis: basis}
}
func (w *walker) id() string { return fmt.Sprintf("gate_%016d", w.Decisions) }
func (w *walker) send(role string, r wire.Request) wire.Response {
	e := Event{Role: role, Request: r}
	if w.opts.Call != nil {
		e.Response = w.opts.Call(r)
	} else {
		key := [2]string{r.Seat, r.CommandID}
		if old, ok := w.seen[key]; ok && r.IsWrite() {
			a, _ := wire.Digest(r)
			b, _ := wire.Digest(old.Request)
			if a != b {
				e.Response = wire.Failure("ID_REUSE")
			} else {
				e.Response = old.Response
				e.Response.Replayed = true
			}
		} else {
			out := w.engine.Prepare(r, nil)
			e.Response = out.Result
			e.fault = evidence.FaultLabel(w.engine, out.Result)
			e.Step = out.Step
			if out.Step != nil && out.Publish() != nil {
				e.Response = wire.Failure("INTERNAL")
			}
			if out.Durable {
				w.seen[key] = e
			}
		}
	}
	w.Coverage["exit."+strconv.Itoa(e.Response.ExitCode())]++
	if w.opts.Observe != nil {
		w.opts.Observe(e)
	}
	return e.Response
}
func (w *walker) act(t turn, all []turn) bool {
	w.Coverage["join."+t.join]++
	// Audit every currently issued prompt, including unselected seats.
	var paths []wire.Path
	if w.opts.Audit {
		for _, x := range all {
			p := w.walk(x, nil, 0)
			if w.Reason != "" || len(p) == 0 {
				return w.fail("no-leaf")
			}
			if x == t {
				paths = p
			}
		}
	} else {
		paths = w.walk(t, nil, 0)
	}
	if len(paths) == 0 || w.Reason != "" {
		return w.fail("no-leaf")
	}
	p := paths[w.rng.IntN(len(paths))]
	a := wire.Action{Kind: p[0].IDs[0], Path: p}
	w.Decisions++
	w.Coverage["kind."+a.Kind]++
	r := w.req("preview", t.seat, t.basis)
	r.Action = &a
	if w.opts.Audit || w.rng.IntN(5) == 0 {
		bad := r
		bad.Action = &wire.Action{Kind: "bad", Path: wire.Path{{Name: "broken", IDs: []string{"bad"}}}}
		if w.send("malformed", bad).ExitCode() != 5 {
			return w.fail("malformed")
		}
	}
	if t.join != "control" && (w.opts.Audit || w.rng.IntN(4) == 0) {
		bad := r
		// Appending after a known leaf cannot be an offered continuation.
		bad.Action = &wire.Action{Kind: a.Kind, Path: append(slices.Clone(p), wire.Step{Name: "extra", IDs: []string{"outside"}})}
		if strings.HasPrefix(a.Kind, "draft.") {
			bad.Action = &wire.Action{Kind: "outside", Path: wire.Path{{Name: "kind", IDs: []string{"outside"}}}}
		}
		if w.send("unlisted", bad).ExitCode() != 2 {
			return w.fail("unlisted")
		}
	}
	if len(w.seats) > 1 && (w.opts.Audit || w.rng.IntN(4) == 0) {
		foreign := w.foreign(r, t, all[0])
		denial := w.send("foreign", foreign)
		if denial.OK || denial.Reject == nil || denial.Reject.Code != "NOT_YOURS" {
			return w.fail("foreign")
		}
	}
	v := w.send("preview", r)
	data, ok := v.Data.(wire.PreviewData)
	if !ok {
		return w.fail("preview")
	}
	reason := "none"
	if data.Stop != nil {
		reason = data.Stop.Reason
	}
	w.Coverage["stop."+reason]++
	r.Cmd = "commit"
	r.CommandID = w.id()
	if strings.HasPrefix(a.Kind, "draft.") {
		r.Cmd = "draft"
	}
	if a.Kind == "undo" {
		r.Cmd = "undo"
		r.To = p[1].Number
		r.Action = nil
		w.Coverage["control.undo"]++
	}
	reply := w.send("write", r)
	if !reply.OK {
		return w.fail("write")
	}
	if w.opts.Audit || w.rng.IntN(4) == 0 {
		if !w.send("retry", r).Replayed {
			return w.fail("retry")
		}
	}
	if w.opts.Audit || w.rng.IntN(4) == 0 {
		r.CommandID += "_stale"
		if w.send("stale", r).ExitCode() != 3 {
			return w.fail("stale")
		}
	}
	return true
}

// Control revisions belong to a seat. The same undo basis may be current or
// stale for a second seat. Probe an actual game prompt instead. Run puts the
// nonempty ready list before controls. No extra random choice is consumed.
func (w *walker) foreign(r wire.Request, selected, firstPrompt turn) wire.Request {
	owner := selected.seat
	if selected.join == "control" {
		owner = firstPrompt.seat
		r = w.req("expand", owner, firstPrompt.basis)
		r.Path = wire.Path{}
	}
	r.Seat = w.seats[(slices.Index(w.seats, owner)+1)%len(w.seats)]
	return r
}
