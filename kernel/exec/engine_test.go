package exec_test

import (
	"bytes"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func TestRestoreCreation(t *testing.T) {
	h := create(t, "serial", "A")
	restored := h.fresh()
	h.g.replay = true
	if err := restored.Restore(checkpoint(t, h.e), *h.journal[0].o.Step); err != nil {
		t.Fatalf("restore creation: %v", err)
	}
	if !bytes.Equal(checkpoint(t, h.e), checkpoint(t, restored)) {
		t.Fatal("different creation frontier")
	}
}

func TestTransactions(t *testing.T) {
	h := create(t, "serial", "A")
	first := checkpoint(t, h.e)
	r := move("A", "p1@1", "draw", 1)
	p := h.send(preview(r))
	if !p.OK {
		t.Fatalf("preview: %#v", p.Reject)
	}
	data := p.Data.(wire.PreviewData)
	if len(data.Events) != 1 || data.Stop == nil || data.Stop.Reason != "random" || !data.Irreversible {
		t.Fatal("invalid preview prefix")
	}
	bad := move("A", "p1@1", "bad", 2)
	checkCode(t, h.send(bad), "ILLEGAL")
	checkCode(t, h.send(move("A", "p1@1", "draw-fault", 3)), "PROVIDER_FAULT")
	if len(h.journal) != 2 || !bytes.Equal(first, checkpoint(t, h.e)) {
		t.Fatal("reject or preview persisted")
	}
	pending := h.e.Prepare(r, nil)
	if !pending.Durable || pending.Publish == nil || !bytes.Equal(first, checkpoint(t, h.e)) {
		t.Fatalf("proposal: %#v", pending.Result.Reject)
	}
	out := h.send(r)
	if !out.OK || out.Rev != 2 || out.Receipt.Events != [2]int64{2, 3} {
		t.Fatalf("write: %#v", out.Reject)
	}
	step := h.journal[2].o.Step
	if step.UndoFloor != 2 || !bytes.Contains(step.Random, []byte(`"counter":"0"`)) || !bytes.Contains(step.Random, []byte(`"raw":"3185397464471143308"`)) {
		t.Fatal("incorrect draw")
	}
	if pending.Publish() == nil || h.journal[2].o.Publish() == nil {
		t.Fatal("double publication")
	}
	calls := h.g.calls
	retry := h.send(r)
	out.Replayed = true
	if !bytes.Equal(encoded(t, out), encoded(t, retry)) || h.g.calls != calls || !h.send(bad).Replayed {
		t.Fatal("retried effects")
	}
	checkCode(t, h.send(move("A", "p1@1", "hidden", 1)), "ID_REUSE")
	checkCode(t, h.send(move("A", "p1@1", "increment", 4)), "STALE_BASIS")
	if len(h.journal) != 3 {
		t.Fatal("transient outcome persisted")
	}
	h.verifyReplay()
}

func TestSettlementDenialIsPrivate(t *testing.T) {
	for _, tc := range []struct{ kind, stop string }{{"draw-reject", "random"}, {"hidden-reject", "hidden"}} {
		h := create(t, "serial", "A")
		before := checkpoint(t, h.e)
		r := move("A", "p1@1", tc.kind, 1)
		p := h.send(preview(r))
		if !p.OK || p.Data.(wire.PreviewData).Stop.Reason != tc.stop || h.g.probes != 0 {
			t.Fatal("preview crossed a boundary")
		}
		result := h.send(r)
		checkCode(t, result, "PROVIDER_FAULT")
		if !bytes.Equal(encoded(t, result), encoded(t, wire.Failure("PROVIDER_FAULT"))) || len(h.journal) != 1 || !bytes.Equal(before, checkpoint(t, h.e)) {
			t.Fatal("late denial disclosed or persisted")
		}
		if !h.send(move("A", "p1@1", "increment", 1)).OK {
			t.Fatal("late denial reserved command ID")
		}
	}
}
