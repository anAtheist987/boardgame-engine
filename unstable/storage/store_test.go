package storage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func fixture(t *testing.T) (Record, Record, Record, Record) {
	t.Helper()
	e := wire.VisibleEvent{Kind: "change", Source: "engine", RuleRef: wire.Refs{"BGE:wire#control"}, Fields: wire.Fields{"value": int64(3)}}
	v := wire.View{}
	hash, err := wire.Digest(v)
	if err != nil {
		t.Fatal(err)
	}
	batch := func(n int) []wire.VisibleEvent {
		events := make([]wire.VisibleEvent, n)
		for i := range events {
			events[i] = e
		}
		return events
	}
	build := func(id, seat string, seq, rev, first, count int64) Record {
		r := Record{
			Request: wire.Request{V: 1, Cmd: "commit", Match: "m1", Seat: seat, CommandID: id, Basis: "p1@1", Action: &wire.Action{Kind: "move", Path: wire.Path{{Name: "kind", IDs: []string{"move"}}}}},
			Result:  wire.Response{V: 1, OK: true, Rev: rev, Receipt: &wire.CommitReceipt{CommandID: id, Rev: rev, Events: [2]int64{first, first + count - 1}, ViewHash: hash}},
			Step:    &Step{Seq: seq, UndoFloor: 1, StateHash: hash, Facts: []byte(`[{"audience":[],"body":{"n":1},"kind":"advance","ruleRef":["DEMO:rules#1"],"ver":1}]`), Random: []byte("[]"), Issued: []byte("[]"), Projections: []byte(`{"private":"canary"}`), Batches: map[string][]wire.VisibleEvent{seat: batch(int(count))}},
		}
		var data wire.WriteData
		for i := int64(0); i < count; i++ {
			data.Events = append(data.Events, wire.StreamEvent{EventID: first + i, Rev: rev, Event: e})
		}
		r.Result.Data = data
		return r
	}
	create := build("demo_create_0001", "A", 1, 1, 1, 1)
	create.Request.Cmd = "new"
	create.Request.Game = "DEMO"
	create.Request.Config = &wire.Config{Seats: []string{"A", "B"}, Scenario: "test"}
	create.Request.Basis = ""
	create.Request.Action = nil
	create.Result.Data = wire.ViewData{Privacy: "uncertified"}
	create.Step.Batches["B"] = batch(1)
	cfg, err := wire.Digest(create.Request.Config)
	if err != nil {
		t.Fatal(err)
	}
	create.Genesis = &Genesis{Seed: [32]byte{3, 4, 5}, Pins: Pins{Game: "DEMO", GameBuild: "g1", ProviderBuild: "p1", Data: "d", Index: "i", Ledger: "l", Config: cfg, Storage: StorageVersion, Canon: CanonVersion, RNG: RNGVersion}}
	private := build("demo_action_0001", "A", 2, 2, 2, 2)
	reject := build("demo_reject_0001", "B", 0, 0, 0, 0)
	reject.Step = nil
	reject.Result = wire.Failure("UNDO_FLOOR")
	reject.Result.Rev = 1
	public := build("demo_action_0001", "B", 3, 2, 2, 1)
	public.Step.Batches["A"] = batch(1)
	return create, private, reject, public
}

func hooks() Recovery {
	return Recovery{CheckPins: func(p Pins) error {
		if p.GameBuild != "g1" {
			return errors.New("unavailable")
		}
		return nil
	}, Replay: func(Record) error { return nil }}
}

func openTest(t *testing.T, dir string, h Recovery) *Store {
	t.Helper()
	s, err := Open(dir, "m1", h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func appendTest(t *testing.T, s *Store, records ...Record) {
	t.Helper()
	for _, r := range records {
		if err := s.Append(r); err != nil {
			t.Fatalf("%s append: %v", r.Request.CommandID, err)
		}
	}
}

func closeTest(t *testing.T, s *Store) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func checkRetry(t *testing.T, s *Store, r Record) {
	t.Helper()
	got, found, err := s.Lookup(r.Request)
	if err != nil || !found || !got.Replayed || got.ExitCode() != r.Result.ExitCode() {
		t.Fatal("retry", found, err)
	}
	got.Replayed = false
	a, errA := wire.Canonical(got)
	b, errB := wire.Canonical(r.Result)
	if errA != nil || errB != nil || !bytes.Equal(a, b) {
		t.Error("original reply changed")
	}
}

func readFile(t *testing.T, dir, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestJournalAndRestart(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, hooks())
	if other, err := Open(dir, "m1", hooks()); err != ErrLocked || other != nil {
		t.Fatal("second owner", err)
	}
	a, b, c, d := fixture(t)
	if _, found, err := s.Lookup(a.Request); err != nil || found {
		t.Fatal("unexpected hit")
	}
	appendTest(t, s, a, b, c, d)
	log := readFile(t, dir, "rules.jsonl")
	if !bytes.HasSuffix(log, []byte("\n")) || bytes.Count(log, []byte("\n")) != 4 {
		t.Fatal("LF framing")
	}
	lines := bytes.Split(log[:len(log)-1], []byte("\n"))
	for _, l := range lines {
		canonical, err := wire.CanonicalJSON(l)
		if err != nil || !bytes.Equal(l, canonical) {
			t.Error("noncanonical line")
		}
	}
	verify := func(s *Store) {
		for _, r := range []Record{a, b, c, d} {
			checkRetry(t, s, r)
			if err := s.Append(r); err != ErrDuplicate {
				t.Error("duplicate", err)
			}
		}
		changed := b.Request
		changed.Basis = "p1@2"
		if _, found, err := s.Lookup(changed); err != ErrIDReuse || found {
			t.Error("id reuse", err)
		}
		got, err := s.Rows("B")
		if err != nil || !reflect.DeepEqual(got, []Row{{0, 1, 1}, {int64(len(log) - len(lines[3]) - 1), 3, 2}}) {
			t.Fatal("B rows", err, got)
		}
		got[0].Seq = 500
		again, _ := s.Rows("B")
		if again[0].Seq != 1 {
			t.Error("mutable rows")
		}
		rows, err := s.Rows("A")
		if err != nil || len(rows) != 3 || rows[1].Events != 3 || rows[2].Events != 4 || rows[1].Offset != int64(len(lines[0])+1) {
			t.Fatal("A rows", rows)
		}
		r, err := s.Read(rows[1].Offset)
		if err != nil || r.Request.CommandID != b.Request.CommandID || r.Step.Batches["A"][0].Fields["value"] != int64(3) {
			t.Fatal("offset read", err)
		}
		r.Result.Receipt.Rev = 42
		checkRetry(t, s, b)
		if _, err := s.Read(1); err != ErrInvalid {
			t.Error("interior offset", err)
		}
		if !bytes.Equal(readFile(t, dir, "rules.jsonl"), log) {
			t.Fatal("lookup modified log")
		}
	}
	verify(s)
	closeTest(t, s)
	var replay []string
	h := hooks()
	h.Replay = func(r Record) error { replay = append(replay, r.Request.Seat+"."+r.Request.CommandID); return nil }
	restarted := openTest(t, dir, h)
	if !reflect.DeepEqual(replay, []string{"A.demo_create_0001", "A.demo_action_0001", "B.demo_action_0001"}) {
		t.Error("replay order", replay)
	}
	verify(restarted)
}

func TestCheckpointAndRestart(t *testing.T) {
	dir := t.TempDir()
	a, b, c, d := fixture(t)
	s := openTest(t, dir, hooks())
	appendTest(t, s, a)
	if err := s.Checkpoint([]byte("first")); err != nil {
		t.Fatal(err)
	}
	appendTest(t, s, b, c)
	payload := []byte{0, 255, 128, 1}
	if err := s.Checkpoint(payload); err != nil {
		t.Fatal(err)
	}
	appendTest(t, s, d)
	closeTest(t, s)
	h := hooks()
	restored, played := 0, 0
	h.Restore = func(first, at Record, data []byte) error {
		restored++
		if first.Genesis == nil || *first.Genesis != *a.Genesis || at.Step.Seq != 2 || !bytes.Equal(data, payload) {
			t.Error("wrong checkpoint boundary")
		}
		return nil
	}
	h.Replay = func(r Record) error {
		played++
		if r.Step == nil || r.Step.Seq != 3 {
			t.Error("expected only tail replay")
		}
		return nil
	}
	s = openTest(t, dir, h)
	if restored != 1 || played != 1 {
		t.Error("restore and replay counts", restored, played)
	}
	for _, r := range []Record{a, b, c, d} {
		checkRetry(t, s, r)
	}
	rows, err := s.Rows("A")
	if err != nil || len(rows) != 3 || rows[2].Events != 4 {
		t.Error("checkpoint skipped indexes", rows, err)
	}
}
