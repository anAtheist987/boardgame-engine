package run

import (
	"testing"
	"time"
)

// No process or signal target. A positive file alone cannot turn an
// uncommitted startup observation into readiness.
func TestReadinessUsesLockedJournal(t *testing.T) {
	dir := join(t.TempDir(), "pending")
	must(t, makeRoot(dir))
	must(t, create(dir, generation{1, "initial", "test"}, nil))
	s, err := open(dir)
	must(t, err)
	const token = "0123456789abcdef0123456789abcdef"
	now := time.Now()
	s.j.Status, s.j.Token, s.j.Reserved = starting, token, now.UTC()
	must(t, s.save())
	h := heartbeat{s.attempt("heartbeat"), now, beat{token, 1, now.UTC()}}
	must(t, save(h.path, h.pulse))
	if ready, err := workerReady(dir, token); err != nil || ready {
		t.Fatal("published name bypassed startup", ready, err)
	}
	if ready, err := workerReady(dir, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); err != invalid || ready {
		t.Fatal("wrong attempt", ready, err)
	}
	// Model time spent synchronizing PID, state and pulse without sleeping
	// or changing the production liveness budget.
	if !h.timely(now.Add(ttl)) || h.timely(now.Add(ttl+time.Nanosecond)) {
		t.Fatal("missed startup pulse boundary")
	}
}

func snapshot(t *testing.T, s *store, label string) {
	t.Helper()
	var j journal
	var reason string
	var pulse beat
	var guard identity
	now := time.Now()
	read := func(path string, dst any) bool { return loadUntil(path, dst, time.Time{}) == nil }
	read(s.path("state"), &j)
	read(s.path("FAILED"), &reason)
	read(s.attempt("heartbeat"), &pulse)
	guardLive := false
	if read(s.path("guard"), &guard) {
		birth, err := process(guard.PID)
		guardLive = err == nil && birth == guard.Birth
	}
	var live bool
	var err error
	if validIdentity(s.j.Worker) {
		live, err = s.live()
	}
	closed, treeErr := treeClosed(s)
	t.Logf("%d %s g%d journal=%s count=%d pulse=%d age=%v worker=%t/%v guard=%t treeClosed=%t/%v ack=%t latch=%q",
		now.UnixMilli(), label, s.gen.Number, j.Status, j.Seal.Count, pulse.Counter, now.Sub(pulse.Wall).Round(time.Millisecond),
		live, err, guardLive, closed, treeErr, exists(s.attempt("ack")), reason)
}

func TestStopAtActiveBoundary(t *testing.T) {
	dir := root(t)
	p := plan(t, 3, "300ms")
	p.Units[1].Argv[2] = "wait"
	s := launched(t, dir, p)
	until(t, func() bool { return exists(s.path("ready")) })
	snapshot(t, s, "second unit")
	started := time.Now()
	r, err := Stop(dir, 8*time.Second)
	t.Logf("stop after %v result=%+v err=%v", time.Since(started), r, err)
	snapshot(t, s, "stop returned")
	if err != nil || !r.Closed || !r.Acknowledged {
		t.Error("missed stop deadline or acknowledgement")
	}
	// Observe late closure separately. It cannot turn a timeout green.
	if st := await(t, dir, Stopped); st.Completed != 2 || exists(s.unit(2)) {
		t.Fatal("wrong stop boundary", st)
	}
	snapshot(t, s, "final")
}

func TestReplacementLease(t *testing.T) {
	loseWorker := armWorkerLoss(t)
	dir := root(t)
	p := plan(t, 2, "0s")
	p.Units[1].Argv[2] = "wait"
	p.Units[1].Argv[3] = "1500ms"
	old := launched(t, dir, p)
	until(t, func() bool { return exists(old.path("ready")) })
	snapshot(t, old, "before loss")
	must(t, loseWorker(old))
	if st := await(t, dir, Failed); st.Completed != 1 {
		t.Fatal(st)
	}
	snapshot(t, old, "drained")
	old, err := open(dir)
	must(t, err)
	n, err := Clear(dir, "traced loss")
	must(t, err)
	next, err := open(dir)
	must(t, err)
	if n != 2 || next.j.Seal != old.j.Seal || next.j.Status != Unknown || exists(next.path("guard")) {
		t.Fatal("invalid generation handoff")
	}
	fresh := launched(t, dir, p)
	defer snapshot(t, fresh, "replacement final")
	snapshot(t, fresh, "replacement ready")
	if fresh.j.Token == old.j.Token || fresh.j.Worker == old.j.Worker {
		t.Fatal("reused attempt")
	}
	await(t, dir, Done)
	seal, err := Verify(dir)
	must(t, err)
	if seal.Count != 2 || exists(old.unit(1)) || !exists(old.path("FAILED")) {
		t.Fatal("lost boundary")
	}
}
