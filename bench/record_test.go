package bench

import (
	"bytes"
	"encoding/csv"
	"testing"

	"bge.invalid/engine/bench/phase"
	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

func TestRecordIntervals(t *testing.T) {
	var buf bytes.Buffer
	w := recorder{csv.NewWriter(&buf), "fixture"}
	good := phase.CommitTimes{Prepare: 5, Append: 10, Write: 2, Flush: 6, Invalidate: 1, Publish: 1, Checkpoint: 10, CacheFlush: 4, Saves: 1, Syncs: 1}
	record := func(seq int, x phase.CommitTimes) {
		w.row(0, "commit", "stream", 31, seq, sample{NS: 33, Service: 33}, x)
	}
	record(32, good)
	line, err := csv.NewReader(&buf).Read()
	check(err)
	if line[9] != "1" || line[14] != "10" || line[15] != "4" {
		t.Fatal("nested time charged twice")
	}
	mustFail(t, func() { record(31, good) })
	for _, change := range []func(*phase.CommitTimes){
		func(x *phase.CommitTimes) { x.Checkpoint = 0 },
		func(x *phase.CommitTimes) { x.Syncs = 0 },
		func(x *phase.CommitTimes) { x.Syncs = 2 },
		func(x *phase.CommitTimes) { x.Saves = 0 },
		func(x *phase.CommitTimes) { x.Flush = x.Append },
	} {
		x := good
		change(&x)
		mustFail(t, func() { record(32, x) })
	}
}

func TestFrontier(t *testing.T) {
	factories := func() []exec.Factory { return []exec.Factory{demo.Factory()} }
	e, q := Frontier(factories, Recipe{Play: Demo}, 0)
	for range 2 {
		o := e.Prepare(q, nil)
		if !o.Result.OK || o.Publish == nil || o.Step.Seq != 2 {
			t.Fatal("frontier moved")
		}
	}
	mustFail(t, func() {
		Frontier(factories, Recipe{Play: func(h *History, _ int) wire.Request { return Demo(h, 0) }}, 1)
	})
	mustFail(t, func() { Frontier(func() []exec.Factory { return nil }, Recipe{Play: Demo}, 0) })
}
