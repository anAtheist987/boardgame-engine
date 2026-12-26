package draft_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

type entry struct {
	request wire.Request
	result  wire.Response
	step    *exec.Step
	saved   []byte
}

type match struct {
	t *testing.T
	exec.Engine
	journal []entry
	parent  string
	writes  int
}

func checkpoint(t *testing.T, engine exec.Engine) []byte {
	t.Helper()
	b, err := engine.Checkpoint()
	if err != nil || len(b) == 0 {
		t.Fatalf("checkpoint: %v", err)
	}
	return b
}

func (m *match) send(r wire.Request, wantCode string) wire.Response {
	m.t.Helper()
	r.V, r.Match = 1, "pair"
	if r.IsWrite() {
		m.writes++
		r.CommandID = fmt.Sprintf("draft_command_%04d", m.writes)
	}
	out := m.Prepare(r, nil)
	if wantCode == "" {
		if !out.Result.OK {
			m.t.Fatalf("%s %s at %s: %s", r.Seat, r.Cmd, r.Basis, out.Result.Reject.Code)
		}
	} else if out.Result.OK || out.Result.Reject.Code != wantCode {
		m.t.Fatalf("%s %s: expected %s, got %v", r.Seat, r.Cmd, wantCode, out.Result.Reject)
	}
	write := r.IsWrite() && out.Result.OK
	if write != (out.Step != nil) || write != (out.Publish != nil) || write != (out.Result.Receipt != nil) ||
		out.Durable != (r.IsWrite() && (write || out.Result.ExitCode() == wire.ExitRejected)) {
		m.t.Fatalf("unexpected proposal for %s", r.Cmd)
	}
	if out.Durable {
		m.journal = append(m.journal, entry{request: r, result: out.Result, step: out.Step})
		if write {
			if err := out.Publish(); err != nil {
				m.t.Fatal(err)
			}
			m.journal[len(m.journal)-1].saved = checkpoint(m.t, m.Engine)
		}
	}
	return out.Result
}

func (m *match) view(seat string) wire.View {
	m.t.Helper()
	return m.send(wire.Request{Cmd: "view", Seat: seat}, "").Data.(wire.ViewData).View
}

func (m *match) basis(seat, join string) string {
	m.t.Helper()
	ps := m.view(seat).Prompts
	if len(ps) != 1 || ps[0].Seat != seat || ps[0].Join != join {
		m.t.Fatalf("expected one %s prompt for %s", join, seat)
	}
	return fmt.Sprintf("%s@%d", ps[0].ID, ps[0].Ver)
}

func action(cmd, seat, basis string, a wire.Action) wire.Request {
	return wire.Request{Cmd: cmd, Seat: seat, Basis: basis, Action: &a}
}

func start(t *testing.T) *match {
	t.Helper()
	engine, err := openTable(auction{})
	if err != nil {
		t.Fatal(err)
	}
	m := &match{t: t, Engine: engine}
	cfg := config()
	m.send(wire.Request{Cmd: "new", Seat: "A", Game: "DEMO", Config: &cfg}, "")
	m.parent = m.basis("A", "ordered")
	m.send(action("commit", "A", m.parent, parentAction("collect")), "")
	return m
}

func TestAllWindowPrivateEdits(t *testing.T) {
	m := start(t)
	a, b := m.basis("A", "all"), m.basis("B", "all")
	// Exercise both the old owner's and the foreign seat's access to the
	// inactive parent. Neither can use it to inspect the child.
	parent := action("preview", "A", m.parent, parentAction("publish"))
	m.send(parent, "STALE_BASIS")
	parent.Seat = "B"
	visibleB := func() []wire.Response {
		return []wire.Response{
			m.send(wire.Request{Cmd: "view", Seat: "B"}, ""),
			m.send(wire.Request{Cmd: "log", Seat: "B"}, ""),
			m.send(wire.Request{Cmd: "expand", Seat: "B", Basis: b}, ""),
			m.send(action("preview", "B", b, bid("private.B.1", 2)), ""),
			m.send(parent, "NOT_YOURS"),
		}
	}
	before := visibleB()
	if len(before[2].Data.(wire.ExpandData).Node.Options) != 2 {
		t.Fatal("expected two initial bids")
	}
	move := action("draft", "A", a, bid("private.A.1", 4))
	m.send(move, "")
	fresh := m.basis("A", "all")
	if fresh == a || !reflect.DeepEqual(before, visibleB()) {
		t.Fatal("private edit failed to refresh just the owner")
	}
	m.send(move, "STALE_BASIS")
	m.send(action("draft", "B", b, bid("private.B.1", 2)), "")
	if m.basis("B", "all") == b || m.basis("A", "all") != fresh {
		t.Fatal("other seat changed the owner's basis")
	}
	m.send(action("draft", "A", fresh, bid("private.A.2", 2)), "")
	view := m.view("A")
	if len(view.Panels) != 2 || view.Panels[0].Props["bid"] != int64(4) || view.Panels[1].Props["bid"] != int64(2) {
		t.Fatal("missing ordered private rows")
	}
	a = m.basis("A", "all")
	saved := checkpoint(t, m.Engine)
	for _, cmd := range []string{"preview", "draft"} {
		r := m.send(action(cmd, "A", a, op("seal", "")), "OVER_BUDGET")
		if !slices.Equal(r.Reject.RuleRef, rules().RuleRef) || !bytes.Equal(saved, checkpoint(t, m.Engine)) {
			t.Fatal("overspend changed the match or lost its citation")
		}
	}
	m.send(action("draft", "A", a, op("remove", "private.A.2")), "")
	sealBasis := m.basis("A", "all")
	m.send(action("draft", "A", sealBasis, op("seal", "")), "")
	if len(m.view("A").Prompts) != 0 {
		t.Fatal("inactive parent or sealed child still actionable")
	}
	// A is now waiting. Even probing the suspended parent or the closed
	// child must not reveal B's continued activity.
	waiting := func() []wire.Response {
		return []wire.Response{
			m.send(wire.Request{Cmd: "wait", Seat: "A", Timeout: 1}, ""),
			m.send(wire.Request{Cmd: "log", Seat: "A"}, ""),
			m.send(wire.Request{Cmd: "expand", Seat: "A", Basis: m.parent}, "STALE_BASIS"),
			m.send(action("preview", "A", sealBasis, op("seal", "")), "STALE_BASIS"),
		}
	}
	quiet := waiting()
	m.send(action("draft", "B", m.basis("B", "all"), bid("private.B.2", 2)), "")
	if !quiet[0].Data.(wire.WaitData).TimedOut || !reflect.DeepEqual(quiet, waiting()) {
		t.Fatal("inactive parent learned about a private edit")
	}
}

func (m *match) log(seat string) []wire.StreamEvent {
	m.t.Helper()
	return m.send(wire.Request{Cmd: "log", Seat: seat}, "").Data.(wire.LogData).Events
}

func (m *match) preview(seat, basis string, a wire.Action, reason string) wire.Response {
	m.t.Helper()
	before := checkpoint(m.t, m.Engine)
	r := m.send(action("preview", seat, basis, a), "")
	p := r.Data.(wire.PreviewData)
	if !p.Irreversible || p.Stop == nil || p.Stop.Reason != reason || !slices.Equal(p.Stop.RuleRef, rules().RuleRef) ||
		len(p.Events) != 0 || !bytes.Equal(before, checkpoint(m.t, m.Engine)) {
		m.t.Fatalf("expected isolated %s stop", reason)
	}
	return r
}

func settle(t *testing.T, order []string) *match {
	t.Helper()
	m := start(t)
	m.send(action("draft", "A", m.basis("A", "all"), bid("private.A.1", 4)), "")
	m.send(action("draft", "B", m.basis("B", "all"), bid("private.B.1", 2)), "")
	seal := op("seal", "")
	first, last := order[0], order[1]
	basis := m.basis(last, "all")
	early := m.preview(last, basis, seal, "other-seat")
	before := m.log(last)
	closed := action("draft", first, m.basis(first, "all"), seal)
	m.send(closed, "")
	m.send(closed, "STALE_BASIS")
	if len(m.view(first).Prompts) != 0 || !reflect.DeepEqual(before, m.log(last)) {
		t.Fatal("first seal leaked readiness or left a prompt open")
	}
	late := m.preview(last, basis, seal, "other-seat")
	if !reflect.DeepEqual(early, late) {
		t.Fatal("last-sealer preview differs from first-sealer preview")
	}
	m.send(action("draft", last, basis, seal), "")
	publish := m.basis("A", "ordered")
	if publish == m.parent || len(m.view("B").Prompts) != 0 {
		t.Fatal("parent did not resume with fresh authority")
	}
	m.send(action("commit", "A", m.parent, parentAction("publish")), "STALE_BASIS")
	logs := map[string][]wire.StreamEvent{}
	for _, seat := range config().Seats {
		v := m.view(seat)
		if len(v.Panels) != 1 || v.Panels[0].ID != "private."+seat+".1" ||
			len(v.Tracks) != 2 || v.Tracks[0].Value != 5 || v.Tracks[1].Value != 5 {
			t.Fatal("premature disclosure or payment")
		}
		logs[seat] = m.log(seat)
		edits := 0
		for _, e := range logs[seat] {
			if e.Event.Kind == "edited" {
				edits++
			}
			if len(e.Event.Fields) != 0 || e.Event.Kind == "publish" {
				t.Fatal("disclosed before publication")
			}
		}
		if edits != 2 {
			t.Fatal("expected only own edit and seal in log")
		}
	}
	m.preview("A", publish, parentAction("publish"), "hidden")
	r := action("commit", "A", publish, parentAction("publish"))
	m.send(r, "")
	paid := checkpoint(t, m.Engine)
	m.send(r, "STALE_BASIS")
	if !bytes.Equal(paid, checkpoint(t, m.Engine)) {
		t.Fatal("second publication changed state")
	}
	for _, seat := range config().Seats {
		v := m.view(seat)
		if len(v.Prompts) != 0 || v.Tracks[0].Value != 1 || v.Tracks[1].Value != 3 {
			t.Fatal("wrong final credit balances or active decisions")
		}
		old, current := logs[seat], m.log(seat)
		if len(current) != len(old)+1 || !reflect.DeepEqual(old, current[:len(old)]) {
			t.Fatal("publication changed old events or emitted twice")
		}
		e := current[len(old)]
		if e.EventID != int64(len(current)) || e.Rev != old[len(old)-1].Rev+1 || e.Event.Kind != "publish" ||
			!reflect.DeepEqual(e.Event.Fields, wire.Fields{"A": int64(4), "B": int64(2)}) {
			t.Fatal("incorrect public totals or seat numbering")
		}
	}
	return m
}

func TestAllWindowSealAndPublish(t *testing.T) {
	ab := settle(t, []string{"A", "B"})
	ba := settle(t, []string{"B", "A"})
	for _, seat := range config().Seats {
		if !reflect.DeepEqual(ab.view(seat), ba.view(seat)) {
			t.Fatal("arrival order changed the settlement")
		}
	}
}

func TestAllWindowFacts(t *testing.T) {
	m := settle(t, []string{"A", "B"})
	// Fold the private facts directly from zero, without even a codec
	// round trip between actions. Only the final fact grants access.
	var state table
	for i, e := range m.journal {
		var facts []exec.Fact
		if json.Unmarshal(e.step.Facts, &facts) != nil || len(facts) != 1 {
			t.Fatalf("expected one fact at step %d", e.step.Seq)
		}
		next, err := (auction{}).Reduce(state, facts[0])
		if err != nil {
			t.Fatalf("fold step %d: %v", e.step.Seq, err)
		}
		final := i == len(m.journal)-1
		for j, peer := range []string{"B", "A"} {
			shown := next.Sheets[j].ObservePart(peer, "bid")
			if !final && len(shown) != 0 || final && (len(shown) != 1 || *shown[0][0].Number != 5-next.Credits[j]) {
				t.Fatalf("wrong grant at step %d", e.step.Seq)
			}
		}
		if final {
			if _, err := (auction{}).Reduce(next, facts[0]); err == nil {
				t.Fatal("paid twice from the same fact")
			}
		}
		state = next
	}
}

// Recovery must succeed even when executing commands is impossible.
type replayOnly struct{ auction }

func (replayOnly) Setup(*exec.Tx[table], wire.Config) error { panic("setup during recovery") }
func (replayOnly) Apply(*exec.Tx[table], string, string, wire.Action) error {
	panic("apply during recovery")
}

func TestAllWindowRecovery(t *testing.T) {
	m := settle(t, []string{"B", "A"})
	// From genesis, and again from each verified frontier, replay the
	// suffix using only the public journal API. Compare private state,
	// issuance and projected history at every step, including mid-join.
	for start := -1; start < len(m.journal); start++ {
		engine, err := openTable(replayOnly{})
		if err != nil {
			t.Fatal(err)
		}
		if start >= 0 {
			at := m.journal[start]
			if err := engine.Restore(at.saved, *at.step); err != nil {
				t.Fatalf("restore %d: %v", start, err)
			}
			if !bytes.Equal(at.saved, checkpoint(t, engine)) {
				t.Fatalf("changed checkpoint %d", start)
			}
		}
		for _, e := range m.journal[start+1:] {
			if err := engine.Replay(e.request, e.result, e.step); err != nil {
				t.Fatalf("replay step %d from %d: %v", e.step.Seq, start, err)
			}
			if !bytes.Equal(e.saved, checkpoint(t, engine)) {
				t.Fatalf("diverged at step %d from %d", e.step.Seq, start)
			}
		}
		last := m.journal[len(m.journal)-1]
		if engine.Replay(last.request, last.result, last.step) == nil || !bytes.Equal(last.saved, checkpoint(t, engine)) {
			t.Fatal("duplicate payment replayed")
		}
		recovered := &match{t: t, Engine: engine}
		for _, seat := range config().Seats {
			if !reflect.DeepEqual(m.view(seat), recovered.view(seat)) || !reflect.DeepEqual(m.log(seat), recovered.log(seat)) {
				t.Fatalf("restored view or log differs from %d", start)
			}
		}
	}
}
