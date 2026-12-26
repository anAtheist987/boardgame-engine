package exec_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

func (h *host) write(r wire.Request) wire.Response {
	h.t.Helper()
	out := h.send(r)
	if !out.OK || out.Receipt == nil || out.Replayed {
		h.t.Fatalf("%s not written: %#v", r.Cmd, out.Reject)
	}
	return out
}

func (h *host) restart() {
	h.t.Helper()
	cp := checkpoint(h.t, h.e)
	e := h.fresh()
	h.g.replay = true
	defer func() { h.g.replay = false }()
	i := len(h.journal) - 1
	for h.journal[i].o.Step == nil {
		i--
	}
	if err := e.Restore(cp, *h.journal[i].o.Step); err != nil {
		h.t.Fatal(err)
	}
	if !bytes.Equal(cp, checkpoint(h.t, e)) {
		h.t.Fatal("checkpoint changed")
	}
	h.e = e
}

func TestIndependentDraftAndSeal(t *testing.T) {
	h := create(t, "all", "A", "B")
	basisB := h.basis("B")
	packet := move("B", basisB, "draft.seal", 1)
	before := func() []byte {
		var b []byte
		for _, r := range []wire.Request{request("view", "B"), request("log", "B"), preview(packet), move("B", "p1@1", "draft.add", 555)} {
			b = append(b, encoded(t, h.send(r))...)
		}
		return b
	}
	original := before()
	if strings.Contains(string(original), canary) {
		t.Fatal("private state leak")
	}
	for i := 1; i <= 5; i++ {
		r := move("A", h.basis("A"), "draft.add", i)
		newBasis := r.Basis
		p := h.send(preview(r))
		if !p.OK || p.Data.(wire.PreviewData).Stop != nil {
			t.Fatalf("edit preview: %#v", p.Reject)
		}
		h.write(r)
		if h.basis("A") == newBasis || h.basis("B") != basisB || !bytes.Equal(original, before()) {
			t.Fatal("independent history diverged")
		}
		if len(h.view("A").Controls) > 0 || len(h.view("B").Controls) > 0 {
			t.Fatal("parallel undo")
		}
	}
	if h.view("A").View.Tracks[1].Value != 5 {
		t.Fatal("candidate read mutated private state")
	}
	stale := move("A", "p1@1", "draft.add", 6)
	checkCode(t, h.send(stale), "STALE_BASIS")
	checkCode(t, h.send(move("A", basisB, "draft.add", 7)), "NOT_YOURS")
	for _, item := range []string{"roll", "fault"} {
		r := move("A", h.basis("A"), "draft.add", 8)
		r.Action.Path[1].IDs[0] = item
		checkCode(t, h.send(r), "PROVIDER_FAULT")
	}
	first := move("A", h.basis("A"), "draft.seal", 6)
	p := h.send(preview(first))
	if !p.OK || p.Data.(wire.PreviewData).Stop.Reason != "other-seat" {
		t.Fatal("first seal preview")
	}
	h.write(first)
	if !bytes.Equal(original, before()) {
		t.Fatal("partial seal leaked")
	}
	if len(h.view("A").View.Prompts) != 0 {
		t.Fatal("sealed draft editable")
	}
	if r, c := h.e.Ready("A", nil); r || c != "" {
		t.Fatal("waiting treated as terminal")
	}
	h.restart()
	last := h.send(preview(packet))
	if !bytes.Equal(encoded(t, p.Data), encoded(t, last.Data)) {
		t.Fatal("readiness leaked to last seat")
	}
	out := h.write(packet)
	if out.Rev != 2 || out.Receipt.Events != [2]int64{2, 2} || !slices.Equal(out.Now.Where, []string{"terminal"}) {
		t.Fatal("wrong visible result")
	}
	step := h.journal[len(h.journal)-1].o.Step
	if step.Seq != 8 || step.UndoFloor != 8 || !bytes.Contains(step.Random, []byte(`"counter":"0"`)) {
		t.Fatal("settlement")
	}
	h.verifyReplay()
	h.restart()
	if !h.send(packet).Replayed {
		t.Fatal("retry after restart")
	}
}

func TestSealOrderEquivalence(t *testing.T) {
	var end []byte
	for _, order := range [][]string{{"B", "A"}, {"A", "B"}} {
		h := create(t, "all", "A", "B")
		for i, s := range order {
			h.write(move(s, h.basis(s), "draft.seal", i+1))
		}
		step := h.journal[2].o.Step
		got := append(encoded(t, h.view("A")), step.Random...)
		if end != nil && !bytes.Equal(got, end) {
			t.Fatal("arrival changed resolution")
		}
		end = got
		h.verifyReplay()
	}
}

func TestAnyPassAndWinner(t *testing.T) {
	for _, kind := range []string{"pass", "win"} {
		h := create(t, "any", "A", "B", "C")
		b, c := h.basis("B"), h.basis("C")
		h.write(move("A", h.basis("A"), "pass", 1))
		h.restart()
		if h.basis("B") != b || h.basis("C") != c || len(h.view("A").View.Prompts) != 0 {
			t.Fatal("pass consumed another prompt")
		}
		h.write(move("B", b, kind, 1))
		if kind == "pass" {
			h.write(move("C", c, kind, 1))
		} else {
			checkCode(t, h.send(move("C", c, "win", 1)), "STALE_BASIS")
		}
		if ready, _ := h.e.Ready("A", nil); !ready {
			t.Fatal("window did not close")
		}
		h.verifyReplay()
	}
}

func TestReopenedWindow(t *testing.T) {
	h := create(t, "any", "A", "B")
	pending := move("B", h.basis("B"), "win", 1)
	h.write(move("A", h.basis("A"), "reopen", 1))
	checkCode(t, h.send(pending), "STALE_BASIS")
	h.write(move("B", h.basis("B"), "win", 1))
	h.verifyReplay()
}

func TestInvalidJoinProgress(t *testing.T) {
	seats := []string{"A", "B", "C"}
	for _, w := range []exec.Window{
		{Join: "all", Members: seats, Sealed: []string{"C", "B"}},
		{Join: "any", Members: seats, Passed: []string{"B", "B"}},
		{Join: "any", Members: seats, Sealed: []string{"B"}},
		{Join: "all", Members: seats, Passed: []string{"B"}},
		{Join: "ordered", Members: seats, Passed: []string{"unknown"}},
	} {
		if _, err := w.Answer("A", false); err == nil {
			t.Fatal("malformed progress accepted")
		}
	}
}

func TestCheckpointBinding(t *testing.T) {
	h := create(t, "serial", "A")
	cp := checkpoint(t, h.e)
	wrong, err := h.factory.Open("m", h.cfg, [32]byte{42})
	if err != nil {
		t.Fatal(err)
	}
	step := *h.journal[0].o.Step
	if wrong.Restore(cp, step) == nil {
		t.Fatal("wrong seed accepted")
	}
	step.Facts = []byte("[]")
	if h.fresh().Restore(cp, step) == nil {
		t.Fatal("mismatched frontier accepted")
	}
}

func TestInterruptAndResume(t *testing.T) {
	h := create(t, "serial", "A", "B")
	suspend := move("A", "p1@1", "interrupt", 1)
	p := h.send(preview(suspend))
	if !p.OK || p.Data.(wire.PreviewData).Stop.Reason != "other-seat" {
		t.Fatal("missing handoff stop")
	}
	h.write(suspend)
	h.restart()
	checkCode(t, h.send(move("A", "p1@1", "increment", 2)), "STALE_BASIS")
	child := move("B", h.basis("B"), "resume", 1)
	h.write(child)
	if h.basis("A") == "p1@1" || h.view("A").View.Tracks[0].Value != 1 || !h.send(child).Replayed {
		t.Fatal("resumption duplicated")
	}
	h.verifyReplay()
}

func TestUndoSuffix(t *testing.T) {
	h := create(t, "serial", "A")
	first := move("A", h.basis("A"), "increment", 1)
	h.write(first)
	h.write(move("A", h.basis("A"), "increment", 2))
	h.restart()
	if got := h.view("A").Controls[0].Basis; got != "ctl.undo@3" {
		t.Fatal(got)
	}
	checkCode(t, h.send(undo("ctl.undo@2", 1, 3)), "STALE_BASIS")
	checkCode(t, h.send(undo("ctl.undo@1", 1, 3)), "NOT_YOURS")
	for i, to := range []int64{0, 3, 4} {
		checkCode(t, h.send(undo("ctl.undo@3", to, 10+i)), "UNDO_FLOOR")
	}
	ex := request("expand", "A")
	ex.Basis = "ctl.undo@3"
	root := h.send(ex).Data.(wire.ExpandData).Node
	if len(root.Options) != 2 || !root.Options[0].Leaf || *root.Options[0].Path[1].Number != 1 || *root.Options[1].Path[1].Number != 2 {
		t.Fatal("small undo tree")
	}
	ex.Path = action("undo").Path
	if out := h.send(ex); !out.OK || *out.Data.(wire.ExpandData).Node.Total != 2 {
		t.Fatal("undo range")
	}
	target := int64(1)
	p := move("A", "ctl.undo@3", "undo", 3)
	p.Action.Path = append(p.Action.Path, wire.Step{Name: "to", Number: &target})
	if out := h.send(preview(p)); !out.OK || !out.Data.(wire.PreviewData).Irreversible {
		t.Fatal("undo preview")
	}
	out := h.write(undo("ctl.undo@3", 1, 3))
	if out.Rev != 4 || len(h.view("A").Controls) > 0 || h.view("A").View.Tracks[0].Value != 0 || h.basis("A") == "p1@1" {
		t.Fatal("undo revived state or prompt")
	}
	for _, id := range []string{"p1@1", "p1@2", "p1@3"} {
		checkCode(t, h.send(move("A", id, "increment", 5)), "STALE_BASIS")
	}
	if replay := h.send(first); !replay.Replayed || replay.Rev != 2 {
		t.Fatal("lost receipt")
	}
	h.write(move("A", h.basis("A"), "increment", 5))
	checkCode(t, h.send(undo("ctl.undo@5", 1, 6)), "UNDO_FLOOR")
	h.verifyReplay()
	h.restart()
}

func TestApplyFaultsAndPolicy(t *testing.T) {
	h := create(t, "serial", "A")
	before := checkpoint(t, h.e)
	for _, kind := range []string{"panic", "fault", "no-op", "invalid", "bad-fields", "bad-audience", "bad-version", "bad-ref", "stuck"} {
		checkCode(t, h.send(move("A", "p1@1", kind, 1)), "PROVIDER_FAULT")
	}
	r := move("A", "p1@1", "hidden", 1)
	denied := h.e.Prepare(r, func(p wire.PreviewData) string {
		if p.Stop == nil || p.Stop.Reason != "hidden" {
			t.Fatal("unchecked preview")
		}
		return "ORDER_BLOCKED"
	})
	checkCode(t, denied.Result, "ORDER_BLOCKED")
	if denied.Durable || h.g.probes != 0 || len(h.journal) != 1 || !bytes.Equal(before, checkpoint(t, h.e)) {
		t.Fatal("failed candidate advanced")
	}
	h.write(r)
	if h.g.probes != 1 || len(h.view("A").Controls) > 0 {
		t.Fatal("hidden boundary")
	}
	h.verifyReplay()
}

func TestRepair(t *testing.T) {
	h := create(t, "repair", "A")
	r := move("A", "ctl.amend@1", "amend", 1)
	r.Action.Path = append(r.Action.Path, wire.Step{Name: "reason", IDs: []string{"clerical"}}, wire.Step{Name: "patch", IDs: []string{"inc"}})
	checkCode(t, h.send(r), "CONFIRM_REQUIRED")
	res := h.e.Prepare(r, func(p wire.PreviewData) string {
		if !p.Irreversible || len(p.Events) != 1 || p.Events[0].Source != "referee" {
			t.Fatal("missing repair preview")
		}
		return ""
	})
	if !res.Durable || res.Step == nil || !bytes.Contains(res.Step.Issued, []byte(`"Amended":true`)) || res.Step.UndoFloor != 2 || res.Publish() != nil {
		t.Fatal("repair not durable")
	}
	h.journal = append(h.journal, entry{r, res})
	h.restart()
	h.verifyReplay()
}

func TestReplayDivergence(t *testing.T) {
	h := create(t, "serial", "A")
	h.write(move("A", "p1@1", "draw", 1))
	for _, mutate := range []func(*exec.Step){
		func(s *exec.Step) { s.Seq++ },
		func(s *exec.Step) { s.Random = []byte("[]") },
		func(s *exec.Step) { s.Facts = []byte("[]") },
		func(s *exec.Step) { s.Projections = []byte("{}") },
		func(s *exec.Step) { s.StateHash = "wrong" },
		func(s *exec.Step) { s.Issued = []byte("{}") },
		func(s *exec.Step) { s.UndoFloor = 1 },
		func(s *exec.Step) { s.Batches = nil },
		func(s *exec.Step) { h.g.wrong = true },
	} {
		e := h.fresh()
		start, end := h.journal[0], h.journal[1]
		if err := e.Replay(start.r, start.o.Result, start.o.Step); err != nil {
			t.Fatal(err)
		}
		before := checkpoint(t, e)
		step := *end.o.Step
		mutate(&step)
		if e.Replay(end.r, end.o.Result, &step) == nil || !bytes.Equal(before, checkpoint(t, e)) {
			t.Fatal("divergent replay published")
		}
		h.g.wrong = false
	}
	cp := checkpoint(t, h.e)
	if h.fresh().Restore(cp[:len(cp)-1], *h.journal[1].o.Step) == nil {
		t.Fatal("truncated checkpoint")
	}
	h.restart()
}
