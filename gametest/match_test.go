package gametest

import (
	"bytes"
	"errors"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/wire"
)

func demoMatch(t *testing.T, opts ...Option) *Match {
	return New(t, demo.Factory(), wire.Config{Scenario: "single", Seats: []string{"A"}}, opts...)
}
func finish() wire.Request {
	return wire.Request{V: 1, Cmd: "commit", Seat: "A", Match: "test", CommandID: "gametest_cmd_00000001", Basis: "p1@1",
		Action: &wire.Action{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}}}
}

func TestForkAndScript(t *testing.T) {
	cfg := wire.Config{Scenario: "single", Seats: []string{"A"}}
	m := New(t, demo.Factory(), cfg, MatchID("branched"), Seed([32]byte{1}), CheckpointEvery(1))
	cfg.Seats[0] = "B"
	original := m.Journal()
	fork := m.Fork()
	replies := Play(t, fork,
		Move{Request: wire.Request{Cmd: "preview", Seat: "A"}, First: []string{"kind"}},
		Move{Request: wire.Request{Cmd: "commit", Seat: "A"}, First: []string{"kind"}},
		Move{Request: wire.Request{Cmd: "commit", Seat: "A", Basis: "p1@1", Action: finish().Action}, Reject: "STALE_BASIS"})
	if len(replies) != 3 || original.Len() != 1 || m.Journal().Len() != 1 || len(m.Prompts("A")) != 1 || len(fork.Prompts("A")) != 0 || m.SamePosition(fork) {
		t.Fatal("branch isolation")
	}
	a := m.Expand("A", "p1@1", nil).Options[0]
	r := m.Must(m.Commit("A", "p1@1", wire.Action{Kind: a.ID, Path: a.Path}))
	if !m.SamePosition(fork.Restart()) || !m.Journal().Equal(1, fork.Journal(), 1) {
		t.Fatal("branch diverged")
	}
	r.Receipt.Rev = 42
	r.Data.(wire.WriteData).Events[0].Event.Fields["extra"] = true
	j := m.Journal()
	events := j.Events(1, "A")
	events[0].Fields["extra"] = true
	events[0].RuleRef[0] = "changed"
	if len(j.Events(1, "A")[0].Fields) != 0 || j.Events(1, "A")[0].RuleRef[0] == "changed" || len(j.Events(1, "B")) != 0 || j.StateHash(0) == j.StateHash(1) || j.UndoFloor(1) != 1 || len(j.Draws(1)) != 0 {
		t.Fatal("journal alias or wrong evidence")
	}
	m.RestartFromCheckpoint().Restart()
}

// Publication and deliberate damage are executor invariants from DEMO's
// engine_test.go. Exercise them here without adding a public mutation API.
func TestDemoPublicationAndDamagedReplay(t *testing.T) {
	m := demoMatch(t)
	q := finish()
	before := m.snapshot()
	out := m.engine.Prepare(q, nil)
	if !out.Durable || out.Step == nil || out.Publish == nil || !out.Result.OK || !bytes.Equal(before.data, m.snapshot().data) {
		t.Fatal("unpublished write changed head")
	}
	broken := freeze(out.Step)
	broken.Facts = bytes.Replace(broken.Facts, []byte(`"body":{}`), []byte(`"body":{"extra":true}`), 1)
	if bytes.Equal(broken.Facts, out.Step.Facts) || m.engine.Replay(q, out.Result, broken) == nil || !bytes.Equal(before.data, m.snapshot().data) {
		t.Fatal("damaged fact accepted or head changed")
	}
	got := m.Must(m.Do(q))
	if !bytes.Equal(Canonical(t, got), Canonical(t, out.Result)) || out.Publish() == nil {
		t.Fatal("second terminal effect")
	}
	// Exercise the very same closure twice as well as a sibling proposal.
	twin := demoMatch(t)
	proposal := twin.engine.Prepare(q, nil)
	twin.log.append(q, proposal.Result, proposal.Step)
	if proposal.Publish() != nil || proposal.Publish() == nil || !twin.SamePosition(m) {
		t.Fatal("publication was not single-use")
	}
	cp := m.snapshot()
	cp.data[len(cp.data)/2] ^= 1
	if _, err := m.rebuild(cp); err == nil {
		t.Fatal("accepted damaged checkpoint")
	}
	m.log.steps[1].StateHash = "changed"
	if _, err := m.rebuild(checkpoint{}); err == nil {
		t.Fatal("missed replay divergence")
	}
}

type publicationProbe struct {
	exec.Engine
	m         *Match
	damage    bool
	published int
}

func (p *publicationProbe) Prepare(q wire.Request, c func(wire.PreviewData) string) exec.Outcome {
	out := p.Engine.Prepare(q, c)
	if out.Publish != nil {
		if p.damage {
			out.Step.Batches[q.Seat] = nil
		}
		out.Publish = func() error {
			p.published++
			if p.m.Journal().Len() != 2 {
				p.m.t.Fatal("publication before append")
			}
			return errors.New("lost publication")
		}
	}
	return out
}

func TestAppendBeforePublish(t *testing.T) {
	m := demoMatch(t, CheckpointEvery(1))
	p := &publicationProbe{Engine: m.engine, m: m, damage: true}
	m.engine = p
	q := finish()
	if r := m.Do(q); r.OK || r.Reject.Code != "PROVIDER_FAULT" || p.published != 0 || m.Journal().Records() != 1 {
		t.Fatal("invalid batch made durable")
	}
	p.damage = false
	if r := m.Do(q); r.OK || r.Reject.Code != "OUTCOME_UNKNOWN" || p.published != 1 {
		t.Fatal("should suspend")
	}
	if r := m.Do(q); r.OK || r.Reject.Code != "STORE_FAULT" {
		t.Fatal("served suspended match")
	}
	for _, n := range []*Match{m.Restart(), m.RestartFromCheckpoint()} {
		if r := n.Must(n.Do(q)); !r.Replayed || len(n.Prompts("A")) != 0 {
			t.Fatal("lost synced write")
		}
	}
}

func TestDedupeAndFreshIDs(t *testing.T) {
	m := demoMatch(t)
	bad := finish()
	bad.Action.Path = append(bad.Action.Path, wire.Step{Name: "extra", IDs: []string{"x"}})
	if r := m.Do(bad); r.OK || r.Replayed || r.Reject.Code != "ILLEGAL_ACTION" {
		t.Fatal("denial")
	}
	bad.Action.Path[1].IDs[0] = "other"
	if r := m.Do(bad); r.OK || r.Reject.Code != "ID_REUSE" {
		t.Fatal("reused ID")
	}
	bad.Action.Path[1].IDs[0] = "x"
	r := m.Must(m.Commit("A", "p1@1", *finish().Action))
	if r.Receipt.CommandID == bad.CommandID {
		t.Fatal("helper reused an ID")
	}
	n := m.Restart()
	if r := n.Do(bad); r.OK || !r.Replayed || r.Reject.Code != "ILLEGAL_ACTION" || n.Journal().Records() != 3 || n.Journal().Len() != 2 {
		t.Fatal("missing durable replay")
	}
}

func TestOnDemandRestoreUsesLatestPosition(t *testing.T) {
	m := demoMatch(t).RestartFromCheckpoint()
	m.Must(m.Do(finish()))
	if m.cache.count != 0 {
		t.Fatal("on-demand snapshot persisted across writes")
	}
	// A replay of the suffix would fail. Restoring step two requires
	// only the verified frontier and the current image.
	m.log.records[1].request.Basis = "p999@1"
	m.RestartFromCheckpoint()
	if _, err := m.rebuild(checkpoint{}); err == nil {
		t.Fatal("control replay unexpectedly succeeded")
	}
}
