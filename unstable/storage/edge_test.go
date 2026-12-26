package storage

import (
	"bytes"
	"sync"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func TestRejectedSetupThenCreation(t *testing.T) {
	dir := t.TempDir()
	a, b, c, _ := fixture(t)
	failed := Record{Request: a.Request, Result: wire.Response{V: 1, Reject: &wire.Reject{Code: "BAD_SCENARIO", RuleRef: wire.Refs{"DEMO:rules#setup"}}}}
	failed.Request.CommandID = "demo_invalid_001"
	s := openTest(t, dir, hooks())
	if err := s.Append(c); err != ErrInvalid {
		t.Fatal("rejected play before creation", err)
	}
	appendTest(t, s, failed)
	if err := s.Checkpoint([]byte("no game")); err != ErrInvalid {
		t.Error("checkpoint without creation", err)
	}
	closeTest(t, s)
	h := hooks()
	h.Replay = func(Record) error { t.Fatal("replay before creation"); return nil }
	s = openTest(t, dir, h)
	checkRetry(t, s, failed)
	appendTest(t, s, a)
	if err := s.Checkpoint([]byte("state")); err != nil {
		t.Fatal(err)
	}
	appendTest(t, s, b)
	closeTest(t, s)
	restored := false
	h.Restore = func(create, at Record, payload []byte) error {
		restored = create.Genesis != nil && at.Step != nil && at.Step.Seq == 1
		return nil
	}
	h.Replay = func(r Record) error {
		if !restored || r.Step == nil || r.Step.Seq != 2 {
			t.Fatal("wrong checkpoint suffix")
		}
		return nil
	}
	s = openTest(t, dir, h)
	checkRetry(t, s, failed)
	checkRetry(t, s, a)
	checkRetry(t, s, b)
	rows, err := s.Rows("A")
	if !restored || err != nil || len(rows) != 2 || rows[0].Seq != 1 || rows[0].Offset <= 0 {
		t.Fatal("creation offset", rows, err)
	}
	closeTest(t, s)
	n := 0
	h.Restore = nil
	h.Replay = func(r Record) error {
		n++
		if r.Step == nil || r.Step.Seq != int64(n) {
			t.Fatal("wrong replay order")
		}
		return nil
	}
	openTest(t, dir, h)
	if n != 2 {
		t.Fatal("expected create and commit")
	}
}

func TestConcurrentDuplicates(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, hooks())
	a, b, _, _ := fixture(t)
	appendTest(t, s, a)
	var wg sync.WaitGroup
	results := make(chan error, 4)
	for range cap(results) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- s.Append(b)
		}()
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if err != ErrDuplicate {
			t.Error(err)
		}
	}
	if successes != 1 || bytes.Count(readFile(t, dir, "rules.jsonl"), []byte("\n")) != 2 {
		t.Error("expected one successful append")
	}
	checkRetry(t, s, b)
}

func TestLargeRecordAndUndo(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, hooks())
	a, b, _, d := fixture(t)
	b.Step.Projections = append(append([]byte{'"'}, bytes.Repeat([]byte("v"), 150000)...), '"')
	appendTest(t, s, a, b)
	to := int64(1)
	d.Request.Cmd = "undo"
	d.Request.Action = nil
	d.Request.To = &to
	if err := s.Append(d); err != ErrInvalid {
		t.Fatal("undo did not require fresh floor", err)
	}
	d.Step.UndoFloor = 3
	appendTest(t, s, d)
	closeTest(t, s)
	s = openTest(t, dir, hooks())
	rows, err := s.Rows("A")
	if err != nil || len(rows) != 3 {
		t.Fatal("undo discarded history", err)
	}
	r, err := s.Read(rows[1].Offset)
	if err != nil || !bytes.Equal(r.Step.Projections, b.Step.Projections) {
		t.Fatal("large projection lost", err)
	}
	checkRetry(t, s, b)
	checkRetry(t, s, d)
}
