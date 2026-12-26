package conformance

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	k "bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/provider/examples"
	"bge.invalid/engine/wire"
)

// This test-only title records both a host draw and a public choice in
// the fact. Both choices are legal and fully replayable. Only the planted
// variant changes the choice between identical live executions.
type probe struct {
	examples.Demo
	changed, alternate bool
	failAfter          string
}

func (g *probe) Apply(tx *k.Tx[string], seat, key string, a wire.Action) error {
	if a.Kind != "finish" {
		return g.Demo.Apply(tx, seat, key, a)
	}
	if tx.Read() != "play" {
		panic("unexpected input")
	}
	refs := wire.Refs{"DEMO:rules#1"}
	n, err := tx.Draw(1<<40, refs)
	if err != nil {
		return err
	}
	body, err := wire.Canonical(wire.Fields{"roll": n, "choice": g.changed})
	if err != nil {
		return err
	}
	if g.alternate {
		g.changed = !g.changed
	}
	err = tx.Emit(k.Fact{Kind: "ended", Ver: 1, Audience: []string{seat}, RuleRef: refs, Body: body})
	if err != nil {
		return err
	}
	if g.failAfter != "" {
		// Test witness only. This point is unreachable until the engine
		// acknowledges reduce, redact and allow and the draw has succeeded.
		if err := os.WriteFile(g.failAfter, body, 0600); err != nil {
			return err
		}
		return errors.New(canary)
	}
	return nil
}

func (g *probe) Reduce(p string, f k.Fact) (string, error) {
	if f.Kind == "ended" {
		f.Body = []byte("{}")
	}
	return g.Demo.Reduce(p, f)
}
func (g *probe) Redact(f k.Fact, seat string) (*wire.VisibleEvent, error) {
	var body struct {
		Roll   int64
		Choice bool
	}
	if err := json.Unmarshal(f.Body, &body); err != nil {
		return nil, err
	}
	f.Body = []byte("{}")
	e, err := g.Demo.Redact(f, seat)
	if e != nil {
		e.Fields = wire.Fields{"roll": body.Roll, "choice": body.Choice}
	}
	return e, err
}
func (g *probe) Allow(ns, kind string, fields wire.Fields) bool {
	_, roll := fields["roll"].(int64)
	_, choice := fields["choice"].(bool)
	return ns == "event" && kind == "ended" && len(fields) == 2 && roll && choice
}

func difference(a, b [][]byte) int {
	if len(a) != len(b) {
		return 0
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return i
		}
	}
	return -1
}

type execution struct {
	engine           k.Engine
	requests         []wire.Request
	rows             [][]byte
	creation, commit k.Outcome
}

func newExecution(t *testing.T, f k.Factory, match string, seed byte) *execution {
	r := vectors(t)
	bad := r("commit")
	bad.CommandID = "bad_action_00001"
	bad.Action.Kind = "other"
	bad.Action.Path[0].IDs[0] = "other"
	requests := []wire.Request{r("new"), r("expand"), bad, r("preview"), r("commit"), r("view"), r("log")}
	if match == "second" {
		// Keep this match in play while the first has already finished.
		requests = append(requests[:4:4], append([]wire.Request{r("expand")}, requests[4:]...)...)
	}
	for i := range requests {
		requests[i].Match = match
	}
	e, err := f.Open(match, *requests[0].Config, [32]byte{seed})
	check(t, err)
	return &execution{engine: e, requests: requests}
}
func (x *execution) step(t *testing.T, i int) {
	t.Helper()
	r := x.requests[i]
	o := x.engine.Prepare(r, nil)
	switch {
	case r.Cmd == "new":
		publish(t, o)
		x.creation = o
	case r.Cmd == "commit" && r.Action.Kind == "other":
		if o.Result.Reject == nil || o.Result.Reject.Code != "ILLEGAL_ACTION" || !o.Durable || o.Step != nil {
			t.Fatal("denial changed")
		}
	case r.Cmd == "commit":
		publish(t, o)
		if string(o.Step.Random) == "[]" {
			t.Fatal("missing draw")
		}
		x.commit = o
	case r.Cmd == "preview":
		p, ok := o.Result.Data.(wire.PreviewData)
		if !ok || p.Stop == nil || p.Stop.Reason != "random" || len(p.Events) > 0 || !p.Irreversible {
			t.Fatal("preview crossed draw")
		}
	default:
		if !o.Result.OK {
			t.Fatal("probe read fault", r.Cmd)
		}
	}
	x.rows = append(x.rows, canon(t, o.Result), canon(t, o.Step), checkpoint(t, x.engine))
}
func (x *execution) run(t *testing.T) {
	for i := range x.requests {
		x.step(t, i)
	}
}

func TestInterleavedMatches(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pids")
	s := childSpec("counted-probe", path)
	shared := factory(t, s)
	a := newExecution(t, shared, "first", 1)
	b := newExecution(t, shared, "second", 2)
	for i := range b.requests {
		if i < len(a.requests) {
			a.step(t, i)
		}
		b.step(t, i)
	}
	if bytes.Equal(a.commit.Step.Random, b.commit.Step.Random) {
		t.Fatal("control needs distinct draw streams")
	}
	checkStarts := func(want int) {
		data, err := os.ReadFile(path)
		check(t, err)
		if len(strings.Fields(string(data))) != want {
			t.Fatal("unexpected child count")
		}
	}
	checkStarts(1)
	for i, got := range []*execution{a, b} {
		fresh := newExecution(t, factory(t, s), got.requests[0].Match, byte(i+1))
		fresh.run(t)
		checkStarts(i + 2)
		if j := difference(got.rows, fresh.rows); j >= 0 {
			t.Fatalf("match %d record %d differs from fresh execution", i, j)
		}
	}
}

func TestFreshExecutionAndLiveOnlyDivergence(t *testing.T) {
	for _, mode := range []string{"probe", "live-only"} {
		t.Run(mode, func(t *testing.T) {
			s := childSpec(mode, filepath.Join(t.TempDir(), "runs"))
			first := factory(t, s)
			a := newExecution(t, first, "first", 1)
			a.run(t)
			for _, f := range []k.Factory{first, factory(t, s)} {
				b := newExecution(t, f, "first", 1)
				b.run(t)
				if !bytes.Equal(a.commit.Step.Random, b.commit.Step.Random) {
					t.Fatal("different draw inputs")
				}
				// Replay on a new, non-divergent provider must accept BOTH histories.
				// Replaying a live-only defect will not identify it.
				for _, x := range []*execution{a, b} {
					e := newExecution(t, factory(t, childSpec("probe", "")), "first", 1).engine
					check(t, e.Replay(x.requests[0], x.creation.Result, x.creation.Step))
					check(t, e.Replay(x.requests[4], x.commit.Result, x.commit.Step))
					if !bytes.Equal(checkpoint(t, e), checkpoint(t, x.engine)) {
						t.Fatal("replay mismatch")
					}
				}
				changed := mode == "live-only"
				if (difference(a.rows, b.rows) >= 0) != changed || (!bytes.Equal(a.commit.Step.Facts, b.commit.Step.Facts)) != changed {
					t.Fatal("fresh execution comparator missed or invented a divergence")
				}
				if changed && difference(a.rows, b.rows) != 4*3 {
					t.Fatal("expected first divergence at live commit")
				}
			}
		})
	}
}

func assertDiscarded(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	check(t, err)
	ids := strings.Fields(string(data))
	if len(ids) != 1 {
		t.Fatal("implicit retry")
	}
	pid, err := strconv.Atoi(ids[0])
	check(t, err)
	if !dead(pid) {
		t.Fatal("faulty child retained")
	}
}

func TestFaultAfterAcceptedEmit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pids")
	x := newExecution(t, factory(t, childSpec("after-emit", path)), "first", 1)
	for i := range 4 {
		x.step(t, i)
	}
	before := checkpoint(t, x.engine)
	failed(t, x.engine.Prepare(x.requests[4], nil))
	assertDiscarded(t, path)
	ack, err := os.ReadFile(path + ".ack")
	check(t, err)
	if !bytes.Equal(before, checkpoint(t, x.engine)) {
		t.Fatal("abandoned candidate advanced checkpoint")
	}
	// Explicit retry of the same command, followed by view and log.
	for i := 4; i < len(x.requests); i++ {
		x.step(t, i)
	}
	y := newExecution(t, factory(t, childSpec("probe", "")), "first", 1)
	y.run(t)
	if len(ack) == 0 || !bytes.Contains(y.commit.Step.Facts, ack) {
		t.Fatal("aborted emit used a different draw")
	}
	if i := difference(x.rows, y.rows); i >= 0 {
		t.Fatalf("fault consumed a draw, fact or ID at record %d", i)
	}
}

type forbiddenProjection struct{ examples.Demo }

func (forbiddenProjection) Observe(string, string) (wire.View, error) {
	return wire.View{Panels: []wire.Panel{{ID: "private", Widget: "forbidden", Props: wire.Fields{"text": canary}}}}, nil
}

func TestUnapprovedProjection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pids")
	r := vectors(t)("new")
	e := open(t, factory(t, childSpec("projection", path)), r)
	failed(t, e.Prepare(r, nil))
	assertDiscarded(t, path)
	publish(t, e.Prepare(r, nil))
}
