//go:build history_load

package exec_test

import (
	"bytes"
	"crypto/sha256"
	"runtime"
	"slices"
	"testing"
	"time"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

var historyNow = time.Now

// In-process executor diagnostic only. Excludes the host, journal, startup,
// and fixture construction. Every pair starts with a fresh engine and checks
// the entire re-emitted checkpoint, including the historical projections.
func TestHistoryLoad(t *testing.T) {
	measureHistory(t, create(t, "serial", "A", "B"))
}

// A synthetic seven-seat projection with several fields per event, for
// comparing payload density. This exercises the kernel, not a title.
type wideHistory struct {
	*fixture
	broadcast bool
}

func (g wideHistory) Redact(f exec.Fact, seat string) (*wire.VisibleEvent, error) {
	v, err := g.fixture.Redact(f, seat)
	if err == nil {
		v.Fields["actor"] = "A"
		v.Fields["observer"] = seat
		if g.broadcast {
			v.Fields["observer"] = "all"
		}
		v.Fields["origin"] = "north.2"
		v.Fields["unit"] = "group.13"
		v.Fields["moved"] = true
	}
	return v, err
}

func (g wideHistory) Allow(ns, kind string, fields wire.Fields) bool {
	return ns == "event" && len(fields) == 6 && fields["amount"] != nil
}

func TestHistoryWideLoad(t *testing.T) {
	measureWideHistory(t, false)
}

func TestHistoryBroadcastLoad(t *testing.T) {
	measureWideHistory(t, true)
}

// This short control measures repeated saves on a live engine, which
// checkpointing from a restored prefix alone cannot exercise. It omits
// the authority and file I/O. Keep all proposals and stored rows real.
func TestLiveCheckpointCost(t *testing.T) {
	h := create(t, "serial", "A", "B", "C", "D", "E", "F", "G")
	h.factory = exec.Bind[state](wideHistory{h.g, false}, h.factory.Versions, h.factory.Privacy)
	h.e = h.fresh()
	creation := h.journal[0]
	if err := h.e.Replay(creation.r, creation.o.Result, creation.o.Step); err != nil {
		t.Fatal(err)
	}
	basis := h.basis("A")
	write := func(i int) exec.Outcome {
		kind := "increment"
		if i%2 == 0 {
			kind = "draw"
		}
		out := h.e.Prepare(move("A", basis, kind, i), nil)
		if out.Step == nil || !out.Result.OK || out.Publish() != nil {
			t.Fatalf("write %d", i)
		}
		basis = kernel.Basis(out.Result.Data.(wire.WriteData).View.Prompts[0])
		return out
	}
	var at *exec.Step
	var saves []time.Duration
	start := historyNow()
	for i := 1; i <= 128; i++ {
		at = write(i).Step
		if at.Seq%4 == 0 {
			s := historyNow()
			checkpoint(t, h.e)
			saves = append(saves, historyNow().Sub(s))
		}
	}
	elapsed := historyNow().Sub(start)
	t.Logf("128 decisions including %d saves %v", len(saves), elapsed)
	payload := checkpoint(t, h.e)
	page := request("log", "A")
	after := int64(0)
	page.After, page.Limit = &after, 200
	want := h.e.Prepare(page, nil).Result
	if !want.OK || len(want.Data.(wire.LogData).Events) != 193 {
		t.Fatal("wrong page")
	}
	t.Logf("seq=%d snapshot bytes=%d", at.Seq, len(payload))
	probe := func(name string, f func()) {
		const count = 12
		var times [count]time.Duration
		var before, end runtime.MemStats
		runtime.ReadMemStats(&before)
		for i := range times {
			s := historyNow()
			f()
			times[i] = historyNow().Sub(s)
		}
		runtime.ReadMemStats(&end)
		slices.Sort(times[:])
		t.Logf("%s median=%v mean_bytes=%d mean_allocs=%d", name, (times[5]+times[6])/2,
			(end.TotalAlloc-before.TotalAlloc)/count, (end.Mallocs-before.Mallocs)/count)
	}
	probe("live-save", func() {
		if !bytes.Equal(payload, checkpoint(t, h.e)) {
			t.Fatal("unstable save")
		}
	})
	probe("live-page", func() {
		if !h.e.Prepare(page, nil).Result.OK {
			t.Fatal("live page")
		}
	})
	e := h.fresh()
	probe("restore", func() {
		e = h.fresh()
		if err := e.Restore(payload, *at); err != nil {
			t.Fatal(err)
		}
	})
	if !bytes.Equal(payload, checkpoint(t, e)) || !bytes.Equal(encoded(t, want), encoded(t, e.Prepare(page, nil).Result)) {
		t.Fatal("restore changed bytes")
	}
	probe("restored-save", func() {
		if !bytes.Equal(payload, checkpoint(t, e)) {
			t.Fatal("unstable save after restore")
		}
	})
	r := move("A", basis, "increment", 129)
	probe("prepare", func() {
		if !h.e.Prepare(r, nil).Result.OK {
			t.Fatal("proposal")
		}
	})
}

func measureWideHistory(t *testing.T, broadcast bool) {
	h := create(t, "serial", "A", "B", "C", "D", "E", "F", "G")
	h.factory = exec.Bind[state](wideHistory{h.g, broadcast}, h.factory.Versions, h.factory.Privacy)
	h.e = h.fresh()
	genesis := h.journal[0]
	if err := h.e.Replay(genesis.r, genesis.o.Result, genesis.o.Step); err != nil {
		t.Fatal(err)
	}
	measureHistory(t, h)
}

func measureHistory(t *testing.T, h *host) {
	n := 5000
	if testing.Short() {
		n = 500
	}
	var step *exec.Step
	basis := h.basis("A")
	for i := 1; i <= n; i++ {
		kind := "increment"
		if i%2 == 0 {
			kind = "draw" // private prefix, public outcome, advance the floor
		}
		out := h.e.Prepare(move("A", basis, kind, i), nil)
		if !out.Durable || !out.Result.OK || out.Result.Receipt.Rev != int64(i+1) || out.Publish() != nil {
			t.Fatalf("decision %d", i)
		}
		step = out.Step
		basis = kernel.Basis(out.Result.Data.(wire.WriteData).View.Prompts[0])
	}
	payload := checkpoint(t, h.e)
	t.Logf("seq=%d rows=%d bytes=%d sha256=%x", step.Seq, len(h.cfg.Seats)*(n+1), len(payload), sha256.Sum256(payload))
	h.g.replay = true
	page := request("log", "A")
	after := int64(1)
	page.After, page.Limit = &after, 200
	want := h.e.Prepare(page, nil).Result
	if !want.OK || len(want.Data.(wire.LogData).Events) != 200 {
		t.Fatal("missing historical page")
	}
	var restore, write, read []time.Duration
	for range 20 {
		e := h.fresh()
		start := time.Now()
		if err := e.Restore(payload, *step); err != nil {
			t.Fatal(err)
		}
		restore = append(restore, time.Since(start))
		start = time.Now()
		got := checkpoint(t, e)
		write = append(write, time.Since(start))
		if !bytes.Equal(got, payload) {
			t.Fatal("checkpoint drift")
		}
		start = time.Now()
		gotPage := e.Prepare(page, nil).Result
		read = append(read, time.Since(start))
		if !bytes.Equal(encoded(t, want), encoded(t, gotPage)) {
			t.Fatal("historical page drift")
		}
		for _, seat := range h.cfg.Seats {
			r := request("log", seat)
			after := int64(n)
			if seat == "A" {
				after += int64(n / 2)
			}
			r.After = &after
			out := e.Prepare(r, nil).Result
			if !out.OK || out.Rev != int64(n+1) || out.Data.(wire.LogData).After != after+1 {
				t.Fatal("last event for seat", seat)
			}
			last := out.Data.(wire.LogData).Events[0]
			if last.Rev != out.Rev || last.EventID != after+1 ||
				!bytes.Equal(encoded(t, last.Event), encoded(t, step.Batches[seat][len(step.Batches[seat])-1])) {
				t.Fatal("seat event drift", seat)
			}
		}
	}
	for i, times := range [][]time.Duration{restore, write, read} {
		slices.Sort(times)
		t.Logf("%s median=%v p95=%v", []string{"Restore", "Checkpoint", "Log200"}[i], (times[9]+times[10])/2, times[18])
	}
	// Sample allocations separately so reading runtime counters cannot
	// interrupt a timed pair. Exclude Open and retain no previous engines.
	var allocs, size uint64
	for range 5 {
		e := h.fresh()
		var before, end runtime.MemStats
		runtime.ReadMemStats(&before)
		if err := e.Restore(payload, *step); err != nil {
			t.Fatal(err)
		}
		runtime.ReadMemStats(&end)
		allocs += end.Mallocs - before.Mallocs
		size += end.TotalAlloc - before.TotalAlloc
	}
	t.Logf("Restore mean allocs=%d bytes=%d", allocs/5, size/5)
}
