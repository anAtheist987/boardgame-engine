package storage

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

// Probe the actual gate under the same file lock. Ordinary Open must then
// yield identical results whether or not the probe found usable evidence.
func prefixHit(t *testing.T, dir, match string) bool {
	t.Helper()
	s := newStore(match)
	s.dir = dir
	var err error
	s.lock, err = lock(filepath.Join(dir, "rules.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer closeTest(t, s)
	f, err := os.Open(filepath.Join(dir, "rules.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	s.log = f
	p := s.readCheckpoint()
	if p != nil && p.IndexDigest != "" && s.loadPrefix(p) {
		return true
	}
	if s.seq != 0 || s.head != (location{}) || s.fault != nil || len(s.offsets)+len(s.dedupe)+len(s.rows) != 0 {
		t.Fatal("miss leaked a partial index")
	}
	return false
}

func checkpointTest(t *testing.T, s *Store, data string) {
	t.Helper()
	if err := s.Checkpoint([]byte(data)); err != nil {
		t.Fatal(err)
	}
}

func resealCheckpoint(t *testing.T, raw []byte, change func(*checkpoint)) []byte {
	t.Helper()
	var c checkpoint
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	change(&c)
	c.Checksum = ""
	var err error
	c.Checksum, err = wire.Digest(c)
	if err != nil {
		t.Fatal(err)
	}
	data, err := wire.Canonical(c)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestPrefixGenerations(t *testing.T) {
	dir := t.TempDir()
	a, b, c, d := fixture(t)
	pre := Record{Request: a.Request, Result: wire.Response{V: 1, Reject: &wire.Reject{Code: "BAD_SCENARIO", RuleRef: wire.Refs{"DEMO:rules#setup"}}}}
	pre.Request.CommandID = "demo_invalid_001"
	b.Step.UndoFloor, d.Step.UndoFloor = 2, 2
	s := openTest(t, dir, hooks())
	appendTest(t, s, pre, a, b, c)
	checkpointTest(t, s, "two")
	closeTest(t, s)
	if !prefixHit(t, dir, "m1") || prefixHit(t, dir, "m2") {
		t.Fatal("wrong hit or match")
	}
	original := readFile(t, dir, prefixFile)
	if bytes.Contains(original, []byte("canary")) {
		t.Fatal("raw projections in index")
	}
	if runtime.GOOS == "linux" {
		if info, err := os.Stat(filepath.Join(dir, prefixFile)); err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("index is public")
		}
	}
	h := hooks()
	restored := false
	h.Restore = func(create, at Record, data []byte) error {
		if create.Genesis == nil || at.Step.Seq != 2 || string(data) != "two" {
			t.Fatal("checkpoint after reject selected wrong success")
		}
		restored = true
		return nil
	}
	h.Replay = func(Record) error { t.Fatal("unexpected tail"); return nil }
	s = openTest(t, dir, h)
	if !restored || s.floor != 2 || s.creation == 0 || s.seq != 2 || !bytes.Equal(s.prefix, original) {
		t.Fatal("incorrect recovered bounds")
	}
	checkRetry(t, s, pre)
	checkRetry(t, s, c)
	appendTest(t, s, d)
	if !bytes.Equal(original, readFile(t, dir, prefixFile)) {
		t.Fatal("append published index before checkpoint")
	}
	checkpointTest(t, s, "three")
	closeTest(t, s)
	idx := readFile(t, dir, prefixFile)
	if !bytes.HasPrefix(idx, original) || bytes.Count(idx[len(original):], []byte("\n")) != 1 || !prefixHit(t, dir, "m1") {
		t.Fatal("extension did not produce one new entry")
	}
	h = hooks()
	h.Restore = func(_, at Record, data []byte) error {
		if at.Step.Seq != 3 || string(data) != "three" {
			t.Fatal("stale checkpoint")
		}
		return nil
	}
	warm := openTest(t, dir, h)
	for _, r := range []Record{pre, a, b, c, d} {
		checkRetry(t, warm, r)
		if err := warm.Append(r); err != ErrDuplicate {
			t.Fatal("lost duplicate", err)
		}
	}
	changed := b.Request
	changed.Basis = "p1@42"
	if _, found, err := warm.Lookup(changed); found || err != ErrIDReuse {
		t.Fatal("wrong request binding")
	}
	closeTest(t, warm)
	for _, remove := range []bool{false, true} {
		if remove {
			for _, name := range []string{"checkpoint.json", prefixFile} {
				if err := os.Remove(filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
		}
		h = hooks() // Restore disabled, including with a healthy cache on disk.
		var seq []int64
		h.Replay = func(r Record) error { seq = append(seq, r.Step.Seq); return nil }
		full := openTest(t, dir, h)
		if !slices.Equal(seq, []int64{1, 2, 3}) || warm.head != full.head || warm.seq != full.seq ||
			warm.floor != full.floor || warm.creation != full.creation || warm.pins != full.pins ||
			!reflect.DeepEqual(warm.rows, full.rows) || !reflect.DeepEqual(warm.offsets, full.offsets) ||
			!reflect.DeepEqual(warm.dedupe, full.dedupe) || !bytes.Equal(idx, full.prefix) {
			t.Fatal("recovery differs from full replay")
		}
		closeTest(t, full)
	}
}

func TestPrefixMiss(t *testing.T) {
	dir := t.TempDir()
	a, b, c, d := fixture(t)
	s := openTest(t, dir, hooks())
	appendTest(t, s, a)
	checkpointTest(t, s, "one")
	old := readFile(t, dir, prefixFile)
	appendTest(t, s, b, c)
	checkpointTest(t, s, "two")
	marker, index := readFile(t, dir, "checkpoint.json"), readFile(t, dir, prefixFile)
	appendTest(t, s, d)
	checkpointTest(t, s, "three")
	ahead := readFile(t, dir, prefixFile)
	closeTest(t, s)
	log := readFile(t, dir, "rules.jsonl")

	other := t.TempDir()
	x, err := Open(other, "m2", hooks())
	if err != nil {
		t.Fatal(err)
	}
	a.Request.Match = "m2"
	appendTest(t, x, a)
	checkpointTest(t, x, "foreign")
	closeTest(t, x)
	a.Request.Match = "m1"

	modified := func(from, to string) []byte {
		t.Helper()
		b := bytes.Replace(index, []byte(from), []byte(to), 1)
		if bytes.Equal(index, b) {
			t.Fatal("mutation missed")
		}
		return b
	}
	// Even a self-consistent old verifier marker must force full validation.
	version := modified(prefixVersion, "bge-verified-prefix-v0\n")
	bind := func(data []byte) []byte {
		return resealCheckpoint(t, marker, func(c *checkpoint) { c.IndexDigest = digest(data) })
	}
	legacy := resealCheckpoint(t, marker, func(c *checkpoint) { c.IndexDigest = "" })
	wrongPins := resealCheckpoint(t, marker, func(c *checkpoint) { c.Pins.Index = "other" })
	wrongHead := resealCheckpoint(t, marker, func(c *checkpoint) { c.Prefix = digest(nil) })
	duplicate := modified(c.Request.CommandID, b.Request.CommandID)
	duplicate = bytes.Replace(duplicate, []byte(" B "+b.Request.CommandID), []byte(" A "+b.Request.CommandID), 1)
	badCount := modified(" A 2\n", " A 0\n")
	fake := modified(b.Request.CommandID, "demo_forged_0001")
	fakeMarker := bytes.Replace(marker, []byte(digest(index)), []byte(digest(fake)), 1)
	for _, tc := range []struct {
		name    string
		idx, cp []byte
		restore bool
	}{
		{"absent", nil, marker, true},
		{"truncated", index[:len(index)-1], marker, true},
		{"older", old, marker, true},
		{"newer", ahead, marker, true},
		{"swapped", readFile(t, other, prefixFile), marker, true},
		{"forged identity", fake, marker, true},
		{"forged visibility", modified(" A 2\n", " A 3\n"), marker, true},
		{"corrupt checkpoint digest", fake, fakeMarker, false},
		{"legacy", index, legacy, true},
		{"old verifier", version, bind(version), true},
		{"bad count", badCount, bind(badCount), true},
		{"duplicate identity", duplicate, bind(duplicate), true},
		{"wrong pins", index, wrongPins, false},
		{"wrong head", index, wrongHead, false},
		{"missing checkpoint", index, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, data := range map[string][]byte{prefixFile: tc.idx, "checkpoint.json": tc.cp} {
				if data != nil {
					writeTest(t, dir, name, data)
				} else if err := os.Remove(filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
			if prefixHit(t, dir, "m1") {
				t.Fatal("accepted unusable cache")
			}
			h := hooks()
			restored := false
			h.Restore = func(_, at Record, data []byte) error {
				if string(data) != "two" || at.Step.Seq != 2 {
					t.Fatal("wrong frontier")
				}
				restored = true
				return nil
			}
			var seq []int64
			h.Replay = func(r Record) error { seq = append(seq, r.Step.Seq); return nil }
			got := openTest(t, dir, h)
			want := []int64{1, 2, 3}
			if tc.restore {
				want = want[2:]
			}
			if restored != tc.restore || !slices.Equal(seq, want) || !reflect.DeepEqual(got.rows, s.rows) ||
				!reflect.DeepEqual(got.dedupe, s.dedupe) || !reflect.DeepEqual(got.offsets, s.offsets) {
				t.Fatal("bad fallback")
			}
			for _, r := range []Record{a, b, c, d} {
				checkRetry(t, got, r)
			}
			closeTest(t, got)
			for name, data := range map[string][]byte{prefixFile: tc.idx, "checkpoint.json": tc.cp, "rules.jsonl": log} {
				if data == nil {
					if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
						t.Fatal("query repopulated a cache")
					}
				} else if !bytes.Equal(data, readFile(t, dir, name)) {
					t.Fatal("query changed file")
				}
			}
		})
	}
}
