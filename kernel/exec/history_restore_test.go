package exec_test

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

// Edit only the opaque checkpoint. The verified Step and the checkpoint's
// own frontier are unchanged, including the final visible batch.
func TestHistoryCorruption(t *testing.T) {
	h := create(t, "serial", "A", "B")
	for i, kind := range []string{"increment", "draw", "hidden", "increment"} {
		h.write(move("A", h.basis("A"), kind, i+1))
	}
	cp := checkpoint(t, h.e)
	at := *h.journal[4].o.Step
	reject := func(name string, damaged []byte) {
		t.Helper()
		e := h.fresh()
		if bytes.Equal(cp, damaged) || e.Restore(damaged, at) == nil {
			t.Fatalf("%s: damage not detected", name)
		}
		if e.Check(request("view", "A")) != "NOT_YOURS" || e.Restore(cp, at) != nil {
			t.Fatalf("%s: partial restore", name)
		}
	}

	var doc struct {
		FrontierID, Match string
		Head              json.RawMessage
		Log               []json.RawMessage
	}
	if err := json.Unmarshal(cp, &doc); err != nil || !bytes.Equal(cp, encoded(t, doc)) {
		t.Fatal("checkpoint format")
	}
	rows := slices.Clone(doc.Log)
	doc.Log = slices.Delete(slices.Clone(rows), 2, 3)
	reject("removed", encoded(t, doc))
	doc.Log = slices.Clone(rows)
	doc.Log[1], doc.Log[2] = doc.Log[2], doc.Log[1]
	reject("reordered", encoded(t, doc))
	doc.Log[1] = rows[1]
	reject("duplicated", encoded(t, doc))

	// Swap the writer's private prefix with the other seat's shorter row.
	// The valid JSON, total event count and byte size all survive.
	var row struct {
		Controls json.RawMessage
		Events   map[string]json.RawMessage
	}
	if err := json.Unmarshal(rows[2], &row); err != nil {
		t.Fatal(err)
	}
	row.Events["A"], row.Events["B"] = row.Events["B"], row.Events["A"]
	doc.Log = slices.Clone(rows)
	doc.Log[2] = encoded(t, row)
	reject("seat swap", encoded(t, doc))

	for _, pair := range [][2]string{
		{`"amount":1`, `"amount":2`},
		{`"amount":1`, `"amount":1,"amount":1`},
		{`"amount":1`, `"amount":1.0`},
		{`"amount":1`, `"amount":null`},
		{`"amount":1`, `"amount":9007199254740992`},
		{`"ctl.undo@2"`, `"ctl.undo@1"`},
		{`"created"`, `"changed"`},
		{`"Log":[`, `"Log": [`},
		{`"Match":"m"`, `"Match":"n"`},
	} {
		reject(pair[1], bytes.Replace(cp, []byte(pair[0]), []byte(pair[1]), 1))
	}
	reject("torn", cp[:len(cp)/2])
	reject("trailing", append(slices.Clone(cp), ' '))
	reject("second value", append(slices.Clone(cp), '{', '}'))
}

func TestHistoryRestoreAndReplay(t *testing.T) {
	h := create(t, "repair", "A", "B")
	h.write(move("A", h.basis("A"), "draw", 1))
	h.write(move("A", h.basis("A"), "increment", 2))
	cp := checkpoint(t, h.e)
	restore := func() exec.Engine {
		e := h.fresh()
		input := slices.Clone(cp)
		if err := e.Restore(input, *h.journal[2].o.Step); err != nil {
			t.Fatal(err)
		}
		clear(input)
		return e
	}
	e := restore()
	if h.fresh().Restore(cp, *h.journal[1].o.Step) == nil {
		t.Fatal("checkpoint ahead of frontier")
	}
	for _, seat := range h.cfg.Seats {
		for _, basis := range []string{"ctl.undo@1", "ctl.undo@3", "ctl.amend@1", "ctl.amend@3", "p1@1"} {
			r := request("expand", seat)
			r.Basis = basis
			if e.Check(r) != h.e.Check(r) {
				t.Fatalf("control history for %s at %s", seat, basis)
			}
		}
		for after := int64(0); after <= 4; after++ {
			r := request("log", seat)
			r.After, r.Limit = &after, 1
			got := e.Prepare(r, nil).Result
			if !bytes.Equal(encoded(t, got), encoded(t, h.send(r))) {
				t.Fatal("paged projection drift", seat, after)
			}
			if got.OK && len(got.Data.(wire.LogData).Events) > 0 {
				event := got.Data.(wire.LogData).Events[0].Event
				event.Fields["amount"] = int64(-1)
				event.RuleRef[0] = "T:rules#other"
			}
		}
	}
	clear(checkpoint(t, e))
	if !bytes.Equal(checkpoint(t, e), cp) {
		t.Fatal("mutable alias across history boundary")
	}
	h.write(move("A", h.basis("A"), "draw", 3))
	h.write(move("A", h.basis("A"), "finish", 4))
	if h.fresh().Restore(cp, *h.journal[4].o.Step) == nil {
		t.Fatal("stale checkpoint")
	}
	h.g.replay = true
	for _, record := range h.journal[3:] {
		if err := e.Replay(record.r, record.o.Result, record.o.Step); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(checkpoint(t, e), checkpoint(t, h.e)) {
		t.Fatal("midpoint restore plus replay diverged")
	}
	h.restart()
	h.verifyReplay()
}

// An undo may reach through a replayed tail into the restored prefix.
// Compare live proposals (including proof, receipt and state hash) and
// pages that straddle both representations before a second restart.
func TestHistorySplitUndo(t *testing.T) {
	h := create(t, "repair", "B", "A")
	for i := 1; i <= 3; i++ {
		h.write(move("A", h.basis("A"), "increment", i))
	}
	e := h.fresh()
	cp := checkpoint(t, h.e)
	if err := e.Restore(cp, *h.journal[3].o.Step); err != nil {
		t.Fatal(err)
	}
	clear(cp)
	h.write(move("A", h.basis("A"), "increment", 4))
	tail := h.journal[4]
	if err := e.Replay(tail.r, tail.o.Result, tail.o.Step); err != nil {
		t.Fatal(err)
	}
	for _, r := range []wire.Request{undo("ctl.undo@5", 2, 5), move("A", "", "draw", 6)} {
		if r.Basis == "" {
			r.Basis = h.basis("A")
		}
		out := e.Prepare(r, nil)
		live := h.write(r)
		if !bytes.Equal(encoded(t, out.Result), encoded(t, live)) ||
			!bytes.Equal(encoded(t, out.Step), encoded(t, h.journal[len(h.journal)-1].o.Step)) || out.Publish() != nil {
			t.Fatal("different proposal after restore", r.Cmd)
		}
	}
	for _, seat := range h.cfg.Seats {
		for _, basis := range []string{"ctl.amend@1", "ctl.undo@4", "ctl.undo@5", "ctl.undo@6", "ctl.amend@7", "p1@1"} {
			r := request("expand", seat)
			r.Basis = basis
			if e.Check(r) != h.e.Check(r) {
				t.Fatal("control drift", seat, basis)
			}
		}
		r := request("log", seat)
		after := int64(2)
		r.After, r.Limit = &after, 200
		got := e.Prepare(r, nil).Result
		if !got.OK || len(got.Data.(wire.LogData).Events) < 5 || !bytes.Equal(encoded(t, got), encoded(t, h.send(r))) {
			t.Fatal("split page drift", seat)
		}
	}
	if !bytes.Equal(checkpoint(t, h.e), checkpoint(t, e)) {
		t.Fatal("changed prefix or tail")
	}
	h.e = e
	h.restart()
	h.verifyReplay()
}
