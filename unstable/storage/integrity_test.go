package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func TestCompleteDamageFreezesBeforeReplay(t *testing.T) {
	dir := t.TempDir()
	a, b, _, _ := fixture(t)
	s := openTest(t, dir, hooks())
	appendTest(t, s, a, b)
	if err := s.Checkpoint([]byte("valid")); err != nil {
		t.Fatal(err)
	}
	closeTest(t, s)
	original := readFile(t, dir, "rules.jsonl")
	lines := bytes.Split(original, []byte("\n"))
	second, _, err := decode(lines[1])
	if err != nil {
		t.Fatal(err)
	}
	rewrite := func(change func(*line)) []byte {
		x := second
		step := *second.Step
		x.Step = &step
		change(&x)
		x.Checksum = ""
		var err error
		x.Checksum, err = wire.Digest(x)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := wire.Canonical(x)
		if err != nil {
			t.Fatal(err)
		}
		return bytes.Join([][]byte{lines[0], encoded, nil}, []byte("\n"))
	}
	first, rest, _ := bytes.Cut(original, []byte(","))
	bad := map[string][]byte{
		"checksum":             bytes.Replace(original, []byte("canary"), []byte("damage"), 1),
		"missing checksum":     append([]byte("{"), rest...),
		"duplicate checksum":   append(append(bytes.Clone(first), ','), original[1:]...),
		"escaped checksum key": bytes.Replace(original, []byte(`"checksum"`), []byte(`"\u0063hecksum"`), 1),
		"escaped digest":       bytes.Replace(original, []byte(`"sha256:`), []byte(`"\u0073ha256:`), 1),
		"space after checksum": bytes.Replace(original, []byte(","), []byte(", "), 1),
		"bad JSON":             append(bytes.Clone(original), []byte("{bad}\n")...),
		"blank":                append(bytes.Clone(original), '\n'),
		"CRLF":                 bytes.Replace(original, []byte("\n"), []byte("\r\n"), 1),
		"duplicate key":        bytes.Replace(original, []byte(`"kind":"create"`), []byte(`"kind":"create","kind":"create"`), 1),
		"noncanonical":         append([]byte(" "), original...),
		"missing LF in middle": bytes.Replace(original, []byte("\n"), nil, 1),
		"prev":                 rewrite(func(x *line) { x.Prev = &second.RequestDigest }),
		"seq":                  rewrite(func(x *line) { x.Step.Seq++ }),
		"floor":                rewrite(func(x *line) { x.Step.UndoFloor = 0 }),
		"kind":                 rewrite(func(x *line) { x.Kind = "create" }),
		"request digest":       rewrite(func(x *line) { x.RequestDigest = second.Checksum }),
		"invalid request": rewrite(func(x *line) {
			x.Request = bytes.Replace(x.Request, []byte(`"p1@1"`), []byte(`"p1@0"`), 1)
			x.RequestDigest = digest(x.Request)
		}),
		"invalid response": rewrite(func(x *line) {
			x.Result = bytes.Replace(x.Result, []byte(`"v":1`), []byte(`"v":2`), 1)
		}),
		"opaque null": rewrite(func(x *line) { x.Step.Random = []byte("null") }),
	}
	h := hooks()
	h.Replay = func(Record) error { t.Fatal("replayed corrupt history"); return nil }
	h.Restore = func(Record, Record, []byte) error { t.Fatal("checkpoint hid damaged record"); return nil }
	for name, data := range bad {
		t.Run(name, func(t *testing.T) {
			// Even with a torn suffix, complete damage must leave all bytes intact.
			packet := append(bytes.Clone(data), []byte("partial")...)
			writeTest(t, dir, "rules.jsonl", packet)
			if store, err := Open(dir, "m1", h); store != nil || err != ErrStore {
				t.Fatal("accepted damaged history", err)
			}
			if !bytes.Equal(packet, readFile(t, dir, "rules.jsonl")) {
				t.Error("silent repair")
			}
		})
	}
	if files, err := filepath.Glob(filepath.Join(dir, "rules.torn-*")); err != nil || len(files) != 0 {
		t.Error("premature quarantine", err)
	}
	writeTest(t, dir, "rules.jsonl", original)
	checkRetry(t, openTest(t, dir, hooks()), b)
}

func TestDuplicateIDInCompleteLog(t *testing.T) {
	dir := t.TempDir()
	a, b, _, _ := fixture(t)
	s := openTest(t, dir, hooks())
	appendTest(t, s, a, b)
	prev := s.head.digest
	closeTest(t, s)
	prefix := readFile(t, dir, "rules.jsonl")

	// Make the third record valid in every respect except identity.
	b.Step.Seq = 3
	b.Result.Rev = 3
	b.Result.Receipt.Rev = 3
	b.Result.Receipt.Events = [2]int64{4, 5}
	events := b.Result.Data.(wire.WriteData).Events
	for i := range events {
		events[i].EventID, events[i].Rev = int64(4+i), 3
	}
	install := func() {
		t.Helper()
		packet, err := encode(b, prev)
		if err != nil {
			t.Fatal(err)
		}
		writeTest(t, dir, "rules.jsonl", append(append(bytes.Clone(prefix), packet...), '\n'))
	}
	h := hooks()
	h.Replay = func(Record) error { t.Fatal("replayed duplicate history"); return nil }
	for _, basis := range []string{"p1@1", "p1@2"} {
		b.Request.Basis = basis
		install()
		if store, err := Open(dir, "m1", h); store != nil || err != ErrStore {
			t.Fatal("accepted duplicate ID", basis, err)
		}
	}
	b.Request.CommandID = "demo_action_0002"
	b.Result.Receipt.CommandID = b.Request.CommandID
	install()
	checkRetry(t, openTest(t, dir, hooks()), b)
}

func TestBatchVerificationOrder(t *testing.T) {
	dir := t.TempDir()
	a, b, reject, _ := fixture(t)
	packet := func(r Record, prev string) []byte {
		t.Helper()
		data, err := encode(r, prev)
		if err != nil {
			t.Fatal(err)
		}
		return append(data, '\n')
	}
	h := hooks()
	h.CheckPins = func(Pins) error { t.Fatal("checked pins before completing verification"); return nil }
	h.Replay = func(Record) error { t.Fatal("replayed corrupt prefix"); return nil }
	check := func(log []byte, want error) {
		t.Helper()
		writeTest(t, dir, "rules.jsonl", log)
		if store, err := Open(dir, "m1", h); store != nil || err != want {
			t.Fatalf("first failure: got %v, want %v", err, want)
		}
		if !bytes.Equal(log, readFile(t, dir, "rules.jsonl")) {
			t.Fatal("quarantined tail before checking complete lines")
		}
	}

	// A later decode failure must not hide an earlier version failure.
	a.Genesis.Pins.Storage = "unavailable"
	check(append(packet(a, ""), []byte("{bad}\ntorn")...), ErrPinned)
	a.Genesis.Pins.Storage = StorageVersion

	// The first batch ends with a reject. Carry both the chain and the
	// dedupe index across the boundary, even when seq stays at 1.
	prefix := packet(a, "")
	prev := digest(prefix[:len(prefix)-1])
	for i := 2; i <= 64; i++ {
		reject.Request.CommandID = fmt.Sprintf("reject_%016d", i)
		line := packet(reject, prev)
		prefix = append(prefix, line...)
		prev = digest(line[:len(line)-1])
	}
	for _, bad := range [][]byte{packet(b, digest(nil)), packet(reject, prev), []byte("{bad}\n")} {
		check(bytes.Join([][]byte{prefix, bad, []byte("torn")}, nil), ErrStore)
	}
	writeTest(t, dir, "rules.jsonl", append(prefix, packet(b, prev)...))
	s := openTest(t, dir, hooks())
	checkRetry(t, s, reject)
	checkRetry(t, s, b)
}

func TestInvalidCheckpointFallsBack(t *testing.T) {
	dir := t.TempDir()
	a, b, c, _ := fixture(t)
	s := openTest(t, dir, hooks())
	appendTest(t, s, a, b)
	if err := s.Checkpoint([]byte("state")); err != nil {
		t.Fatal(err)
	}
	appendTest(t, s, c)
	closeTest(t, s)
	original := readFile(t, dir, "checkpoint.json")
	var src checkpoint
	if json.Unmarshal(original, &src) != nil {
		t.Fatal("checkpoint encoding")
	}
	reseal := func(change func(*checkpoint)) []byte {
		x := src
		change(&x)
		x.Checksum = ""
		var err error
		x.Checksum, err = wire.Digest(x)
		if err != nil {
			t.Fatal(err)
		}
		b, err := wire.Canonical(x)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for name, packet := range map[string][]byte{
		"invalid JSON":    original[:len(original)/2],
		"bad checksum":    bytes.Replace(original, []byte("c3RhdGU="), []byte("Y2FjaGU="), 1),
		"wrong prefix":    reseal(func(c *checkpoint) { c.Prefix = src.Checksum }),
		"inside line":     reseal(func(c *checkpoint) { c.Offset-- }),
		"past end":        reseal(func(c *checkpoint) { c.Offset = wire.MaxInt }),
		"wrong pins":      reseal(func(c *checkpoint) { c.Pins.Index = "changed" }),
		"invalid payload": reseal(func(c *checkpoint) { c.Payload = "!" }),
		"K declines":      original,
	} {
		t.Run(name, func(t *testing.T) {
			writeTest(t, dir, "checkpoint.json", packet)
			h := hooks()
			attempted := false
			h.Restore = func(Record, Record, []byte) error { attempted = true; return errors.New("incompatible state") }
			count := 0
			h.Replay = func(r Record) error {
				if count == 0 && r.Genesis == nil {
					t.Error("fallback did not restart")
				}
				count++
				return nil
			}
			s := openTest(t, dir, h)
			if attempted != (name == "K declines") || count != 2 {
				t.Error("fallback", attempted, count)
			}
			checkRetry(t, s, c)
		})
	}
}

func TestPinAndReplayFailures(t *testing.T) {
	dir := t.TempDir()
	a, b, _, _ := fixture(t)
	s := openTest(t, dir, hooks())
	appendTest(t, s, a, b)
	closeTest(t, s)
	original := readFile(t, dir, "rules.jsonl")
	for _, failure := range []string{"pins", "replay"} {
		h := hooks()
		n := 0
		if failure == "pins" {
			h.CheckPins = func(Pins) error { return errors.New("private version canary") }
		}
		h.Replay = func(r Record) error {
			n++
			if r.Step.Seq == 2 {
				return errors.New("private divergence canary")
			}
			return nil
		}
		if other, err := Open(dir, "m1", h); err != ErrPinned || other != nil {
			t.Fatal("did not freeze", err)
		}
		if failure == "pins" && n != 0 || failure == "replay" && n != 2 {
			t.Error("wrong replay count", n)
		}
		if !bytes.Equal(original, readFile(t, dir, "rules.jsonl")) {
			t.Fatal("modified pinned history")
		}
	}
	if other, err := Open(dir, "m2", hooks()); err != ErrStore || other != nil {
		t.Error("cross-match open", err)
	}
	checkRetry(t, openTest(t, dir, hooks()), b)
}

func TestInvalidAppendsDoNotReserveID(t *testing.T) {
	dir := t.TempDir()
	a, b, c, _ := fixture(t)
	s := openTest(t, dir, hooks())
	for _, change := range []func(*Record){
		func(r *Record) { r.Genesis.Pins.ProviderBuild = "" },
		func(r *Record) { r.Genesis.Pins.Config = "wrong" },
		func(r *Record) { r.Genesis.Pins.GameBuild = "wrong" },
		func(r *Record) { r.Genesis.Pins.RNG = "rng-v2" },
		func(r *Record) { delete(r.Step.Batches, "B") },
		func(r *Record) { r.Step.UndoFloor = 0 },
	} {
		x, _, _, _ := fixture(t)
		change(&x)
		if err := s.Append(x); err != ErrInvalid && err != ErrPinned {
			t.Fatal("invalid creation", err)
		}
	}
	appendTest(t, s, a)
	for _, change := range []func(*Record){
		func(r *Record) { r.Step.Seq = 3 },
		func(r *Record) { r.Step.StateHash = "bad" },
		func(r *Record) { r.Step.Issued = []byte(`{"x":1,"x":2}`) },
		func(r *Record) { r.Step.Random = nil },
		func(r *Record) { r.Step.Projections = []byte("null") },
		func(r *Record) { r.Step.Batches["A"][0].Source = "unknown" },
		func(r *Record) { r.Result.Replayed = true },
		func(r *Record) { r.Result.Receipt.CommandID = "wrong_command_id" },
		func(r *Record) { r.Result.Receipt.Events = [2]int64{1, 2} },
		func(r *Record) { r.Result.Data.(wire.WriteData).Events[0].EventID = 3 },
		func(r *Record) { r.Request.Match = "m2" },
		func(r *Record) { r.Request.Cmd = "view" },
		func(r *Record) { r.Genesis = a.Genesis },
	} {
		_, x, _, _ := fixture(t)
		change(&x)
		if err := s.Append(x); err != ErrInvalid {
			t.Fatal("malformed commit", err)
		}
	}
	appendTest(t, s, b)
	for _, code := range []string{"USAGE", "NOT_YOURS", "STALE_BASIS", "ID_REUSE", "LEASE_HELD", "ORDER_BLOCKED", "CONFIRM_REQUIRED", "PROVIDER_FAULT", "INTERNAL", "OUTCOME_UNKNOWN", "STORE_FAULT", "RULES_PINNED"} {
		x := c
		x.Result = wire.Failure(code)
		if err := s.Append(x); err != ErrInvalid {
			t.Fatal("persisted", code, err)
		}
	}
	appendTest(t, s, c)
	checkRetry(t, s, c)
	closeTest(t, s)
	if err := s.Append(c); err != ErrStore {
		t.Error("closed append", err)
	}
}
