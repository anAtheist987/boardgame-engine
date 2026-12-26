package exec

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

func recovery(err *error) {
	if recover() != nil {
		*err = errors.New("RULES_PINNED")
	}
}

// Replay only folds facts. In particular there is no Setup, Apply, Expand,
// policy check or fresh choice on recovery. Refuse divergence before swap.
func (e *engine[S]) Replay(r wire.Request, result wire.Response, step *Step) (err error) {
	defer recovery(&err)
	if step == nil {
		require(!result.OK && result.ExitCode() == wire.ExitRejected, "invalid replay denial")
		return nil
	}
	d, code := e.check(r)
	require(code == "" && r.IsWrite() && step.Seq == e.head.Seq+1, "replay request or sequence mismatch")
	var facts []Fact
	var proof evidence
	var draws []kernel.Attempt
	require(json.Unmarshal(step.Facts, &facts) == nil && len(facts) > 0 &&
		json.Unmarshal(step.Issued, &proof) == nil && json.Unmarshal(step.Random, &draws) == nil, "invalid journal step fields")
	c := e.start(r, d, false)
	if !c.edit && d.Window != nil {
		require(proof.Answer != nil, "missing recorded window answer")
		pass := d.Join == "any" && proof.Answer.Winner == ""
		_, err = c.join(pass)
		require(err == nil && same(c.proof.Answer, proof.Answer), "window answer diverged")
	}
	prefix := len(c.proof.Stops)
	require(len(proof.Stops) >= prefix && same(proof.Stops[:prefix], c.proof.Stops), "window stop prefix diverged")
	for _, b := range proof.Stops[prefix:] {
		if b.Reason == "random" {
			require(len(c.draws) < len(draws), "missing recorded draw")
			a := draws[len(c.draws)]
			_, err = c.draw(a.Bound, b.RuleRef)
			require(err == nil, "invalid replay draw")
		} else {
			require(c.boundary(b) == nil, "invalid replay boundary")
		}
	}
	if r.Cmd == "undo" {
		require(c.undo(*r.To) == nil, "invalid replay undo")
	} else {
		for _, f := range facts {
			require(c.emit(f) == nil, "replay reduction failed")
		}
	}
	out := e.finish(r, c)
	require(out.Step != nil && sameStep(*out.Step, *step) && same(out.Result, result), "replayed step or reply diverged")
	return out.Publish()
}

type checkpoint struct {
	Match      string
	FrontierID string
	Head       frontier
}

// Bind even a pre-draw checkpoint to the seed and exact verified step.
func (e *engine[S]) checkpointID(at Step) string {
	id, err := wire.Digest(struct {
		Seed [32]byte
		Step Step
	}{e.seed, at})
	require(err == nil, "checkpoint identity digest failed")
	return id
}

// ConfirmedSeq lets the host check that an automatic shutdown snapshot
// belongs to the published journal head before encoding it.
func (e *engine[S]) ConfirmedSeq() int64 { return e.head.Seq }

func (e *engine[S]) Checkpoint() (data []byte, err error) {
	defer recovery(&err)
	require(e.head.Seq > 0, "cannot checkpoint before genesis")
	return checkpoint{e.match, e.frontierID, e.head}.encode(e.history), nil
}

// Restore builds privately from the verified frontier and checksums. Only
// the projected journal is needed to reconstruct earlier visible rows.
func (e *engine[S]) Restore(payload []byte, at Step) (err error) {
	defer recovery(&err)
	require(e.head.Seq == 0, "restore requires an empty engine")
	cp := checkpoint{Match: e.match, FrontierID: e.checkpointID(at)}
	history := cp.readHead(payload)
	h := cp.Head
	require(h.Seq == at.Seq && h.Seq > 0 && h.Floor == at.UndoFloor && e.hash(h) == at.StateHash, "checkpoint frontier mismatch")
	var proof evidence
	require(json.Unmarshal(at.Issued, &proof) == nil && proof.Amended == h.Amended, "checkpoint amendment mismatch")
	tmp := *e
	tmp.frontierID = cp.FrontierID
	tmp.rows = map[string]Progress{}
	var last map[string][]wire.VisibleEvent
	tmp.history, last = cp.readHistory(history, tmp.rows)
	require(same(last, at.Batches), "checkpoint batch mismatch")
	c := candidate[S]{engine: &tmp}
	x, live := c.inspect(h.State)
	tmp.live = live
	// readHead verified the complete canonical head, including State.
	// save independently freezes the provider output into canonical bytes.
	require(x.serial == h.Serial && same(x.decisions, proof.Active) && bytes.Equal(e.save(e.load(h.State)), h.State), "checkpoint decision or codec mismatch")
	tmp.views = map[string]projection{}
	for _, s := range e.seats {
		rows := tmp.rows[s]
		controls := tmp.history.controls(rows[len(rows)-1].Offset)
		undo := slices.ContainsFunc(controls, func(c wire.Control) bool { return c.Kind == "undo" })
		p, err := project(x.observations[s], h.Books[s], e.seats, e.privacy, x.terminal, undo, e.game.Allow)
		require(err == nil, "invalid restored projection")
		p.controls(rows.Rev())
		tmp.views[s] = p
	}
	require(same(tmp.views, at.Projections), "checkpoint views diverged")
	tmp.head, tmp.shared, tmp.decisions = h, x.shared, x.decisions
	tmp.undo = restoredPrefix(h)
	*e = tmp
	return nil
}
