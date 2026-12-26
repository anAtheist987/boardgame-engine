package exec

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

type inspection struct {
	decisions    map[string][]Decision
	shared       map[string]string
	observations map[string]observation
	serial       string
	terminal     bool
}

// Normalize at every endpoint, including speculative ones. Share only
// the decode of these bytes. A private field in c.state may differ.
func (c *candidate[S]) inspect(state json.RawMessage) (inspection, *S) {
	at := callback{"Decode", c.actor}
	defer at.guard()
	x := inspection{decisions: map[string][]Decision{}, shared: map[string]string{}, observations: map[string]observation{}}
	windows := map[string]Window{}
	ordered := map[string]bool{}
	var count int
	live := c.normalized
	if c.live != nil && live == nil {
		value := c.load(state)
		live = &value
	}
	for i, s := range c.seats {
		at = callback{"Decode", s}
		var data S
		if live == nil {
			data = c.load(state)
		} else {
			data = *live
		}
		at.method = "Status"
		status, err := c.game.Status(data, s)
		checked(err)
		require(i == 0 || status.Terminal == x.terminal, "seats disagree on terminal status")
		x.terminal = status.Terminal
		x.shared[s] = status.Shared
		status.Where = slices.Clone(status.Where)
		status.WaitingOn = slices.Clone(status.WaitingOn)
		at.method = "Observe"
		v, err := c.game.Observe(data, s)
		checked(err)
		x.observations[s] = observation{freezeView(v), status.Where, status.WaitingOn, status.Amend}
		at.method = "Decisions"
		ds, err := c.game.Decisions(data, s)
		checked(err)
		ds = slices.Clone(ds)
		for j, d := range ds {
			require(kernel.ValidDecision(d) && d.Key != "ctl.amend" && d.Key != "ctl.undo", "invalid decision or reserved key")
			ds[j].Tags = slices.Clone(d.Tags)
			ds[j].RuleRef = slices.Clone(d.RuleRef)
			require(!ordered[d.Key], "duplicate ordered key")
			if d.Join == "ordered" {
				_, used := windows[d.Key]
				require(!used, "ordered key also used by a window")
				ordered[d.Key] = true
				x.serial = s
			}
			if d.Join == "all" {
				require(status.Shared != "", "independent collection missing shared context")
			}
			require(d.Join == "ordered" || d.Window != nil, "non-ordered decision missing window")
			if d.Window != nil {
				w := cloneWindow(*d.Window)
				ds[j].Window = &w
				require(w.Join == d.Join && w.Valid() && slices.Contains(w.Eligible(), s), "invalid window or ineligible seat")
				for _, member := range w.Members {
					require(slices.Contains(c.seats, member), "window member outside roster")
				}
				prev, exists := windows[d.Key]
				require(!exists || same(prev, w), "inconsistent windows")
				windows[d.Key] = w
			}
			count++
		}
		x.decisions[s] = ds
		if c.collecting {
			at.method = "Status"
			require(c.shared[s] == status.Shared, "shared context changed during collection")
			at.method = "Decisions"
			if s != c.actor {
				require(same(c.decisions[s], withoutProgress(ds, c.decisions[s])), "other seat's decisions changed during collection")
			}
		}
	}
	at.seat = c.actor
	require((count == 0) == x.terminal, "terminal status disagrees with active decision count")
	if count != 1 {
		x.serial = ""
	}
	for _, s := range c.seats {
		for _, d := range x.decisions[s] {
			if d.Window == nil {
				continue
			}
			for _, member := range d.Window.Eligible() {
				at.seat = member
				require(slices.ContainsFunc(x.decisions[member], func(other Decision) bool { return other.Key == d.Key && other.Window != nil }), "missing decision for eligible member")
			}
		}
	}
	at.seat = c.actor
	if a := c.proof.Answer; a != nil && len(a.Eligible()) > 0 {
		require(same(windows[c.d.Key], *a), "window does not match Join")
	}
	if c.edit {
		require(same(windows[c.d.Key], *c.d.Window), "draft edit changed window")
	}
	if c.actor != "" && c.head.Serial == c.actor && x.serial != "" && x.serial != c.actor && !c.control {
		at.method = "Apply"
		require(slices.ContainsFunc(c.proof.Stops, func(b wire.Stop) bool { return b.Reason == "other-seat" }), "seat handoff missing boundary")
	}
	return x, live
}

// A seal updates private group progress only. A different member's visible
// choice and decision-relevant context must remain unchanged.
func withoutProgress(ds, old []Decision) []Decision {
	out := slices.Clone(ds)
	for i := range out {
		if i < len(old) && out[i].Join == "all" {
			out[i].Window = old[i].Window
		}
	}
	return out
}

func (e *engine[S]) hash(head frontier) string {
	digest, err := wire.Digest(struct {
		Versions kernel.Versions
		Head     frontier
	}{e.pins, head})
	checked(err)
	return digest
}

func (e *engine[S]) finish(r wire.Request, c *candidate[S]) Outcome {
	atCall := callback{"Encode", r.Seat}
	defer atCall.guard()
	seq := e.head.Seq + 1
	h := frontier{Seq: seq, Floor: e.head.Floor, Counter: strconv.FormatUint(c.rng.Counter(), 10), State: c.frozen(),
		Books: map[string]Issuer{}, Amended: e.head.Amended || c.d.Key == "ctl.amend"}
	x, live := c.inspect(h.State)
	h.Serial = x.serial
	c.proof.Active = x.decisions
	c.proof.Amended = h.Amended
	extended := false
	if seq == 1 || c.control || len(c.proof.Stops) > 0 {
		h.Floor = seq
	} else if e.head.Serial == r.Seat && (h.Serial == r.Seat || x.terminal) {
		h.Back = append(slices.Clip(e.head.Back), e.head.State)
		extended = true
	}
	views := map[string]projection{}
	log := batch{map[string][]wire.VisibleEvent{}, map[string][]wire.Control{}}
	for i, s := range e.seats {
		atCall = callback{"Decisions", s}
		old := e.head.Books[s]
		if seq == 1 {
			old = Issuer{Seat: s, Ordinal: i}
		}
		consumed := r.Basis
		if c.proof.Answer != nil && len(c.proof.Answer.Eligible()) == 0 {
			// Reopening the same window also retires losing seats' bases.
			for _, issued := range old.Open {
				if issued.Key == c.d.Key {
					consumed = kernel.Basis(issued.Prompt)
				}
			}
		}
		book, err := old.Refresh(x.decisions[s], consumed, c.control)
		checked(err)
		h.Books[s] = book
		atCall.method = "Observe"
		p, err := project(x.observations[s], book, e.seats, e.privacy, x.terminal, len(h.Back) > 0 && r.Seat == s, e.allow)
		checked(err)
		events, err := p.batch(e.views[s], e.rows[s].Rev(), s == r.Seat, c.batches[s])
		checked(err)
		require(!c.collecting || s == r.Seat || len(events) == 0, "collection changed another seat's projection")
		if c.d.Key == "ctl.amend" {
			atCall.method = "Redact"
			reason := r.Action.Path[1].IDs[0]
			require(slices.ContainsFunc(events, func(v wire.VisibleEvent) bool {
				summary, _ := v.Fields["summary"].(string)
				return v.Source == "referee" && v.Fields["referee"] == r.Seat && v.Fields["reason"] == reason && summary != ""
			}), "repair missing referee event")
		}
		if len(events) > 0 {
			log.Events[s] = events
			log.Controls[s] = p.Data.Controls
		}
		views[s] = p
	}
	atCall = callback{"Publish", r.Seat}
	packet := string(canonical(log))
	reader := historyReader(packet)
	positions := reader.batch(h.Books, nil, nil)
	require(len(reader) == 0, "invalid history batch")
	link := historyChain{previous: []byte(e.head.History)}
	link.extend(packet)
	h.History = string(link.previous)
	hash, undo := e.proposalHash(h, extended)
	step := &Step{Seq: seq, UndoFloor: h.Floor, StateHash: hash, Random: canonical(c.draws), Facts: canonical(c.facts),
		Issued: canonical(c.proof), Projections: encodeViews(views), Batches: map[string][]wire.VisibleEvent{}}
	for _, s := range e.seats {
		for _, v := range log.Events[s] {
			step.Batches[s] = append(step.Batches[s], kernel.CloneEvent(v))
		}
	}
	events, err := e.rows[r.Seat].Number(log.Events[r.Seat])
	checked(err)
	at := position{e.match, r.Seat, e.rows[r.Seat].Rev() + 1, views[r.Seat]}
	result := at.written(r.CommandID, events, seq == 1)
	require(result.OK, "invalid receipt")
	frontierID := e.checkpointID(*step)
	return Outcome{Result: result, Durable: true, Step: step, Publish: func() error {
		if e.head.Seq+1 != seq {
			return errors.New("stale proposal")
		}
		e.head, e.views, e.shared, e.decisions = h, views, x.shared, x.decisions
		e.live = live
		e.frontierID = frontierID
		e.undo = undo
		e.history.add(packet, positions, e.rows, seq)
		return nil
	}}
}
