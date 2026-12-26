//go:build bge_test

package storage

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

const reportFile = "bge-cache-report.json"

func noReport(t *testing.T) {
	t.Helper()
	if _, err := os.Lstat(reportFile); !os.IsNotExist(err) {
		t.Fatal("unexpected report")
	}
}

func expectReport(t *testing.T, seq, offset, lines, restored, replayed, opens, writes, checkpoints, indexes int64) {
	t.Helper()
	want := fmt.Sprintf(`{"v":1,"verifier":"bge-verified-prefix-v1","indexHit":%t,
		"verifiedPrefixSeq":%d,"verifiedPrefixBytes":%d,"fullLines":%d,
		"restoredSeq":%d,"replayed":%d,"openSyncs":%d,"appendSyncs":%d,
		"checkpointSyncs":%d,"indexSyncs":%d}`, seq != 0, seq, offset, lines, restored, replayed, opens, writes, checkpoints, indexes)
	b, err := os.ReadFile(reportFile)
	if err != nil {
		t.Fatal("missing report")
	}
	got, err1 := wire.CanonicalJSON(b)
	expected, err2 := wire.CanonicalJSON([]byte(want))
	if err1 != nil || err2 != nil || !bytes.Equal(got, expected) {
		t.Fatal("unexpected report shape or counters")
	}
	if info, err := os.Stat(reportFile); err != nil || runtime.GOOS == "linux" && info.Mode().Perm()&0077 != 0 {
		t.Fatal("report permissions")
	}
}

func TestCacheObservation(t *testing.T) {
	t.Setenv("BGE_TEST_CACHE_MODE", "")
	t.Setenv("BGE_TEST_CACHE_REPORT", "")
	src := t.TempDir()
	a, b, c, d := fixture(t)
	s := openTest(t, src, hooks())
	appendTest(t, s, a, b, c)
	checkpointTest(t, s, "two")
	end := s.head.end
	appendTest(t, s, d)
	closeTest(t, s)
	for _, tc := range []struct {
		name, mode string
		hit        bool
		restored   int64
	}{
		{"healthy", "", true, 2},
		{"off", "off", false, 2},
		{"stale", "stale", false, 2},
		{"wrong pins", "wrong-pin", false, 2},
		{"absent index", "", false, 2},
		{"journal only", "", false, 0},
		{"declined", "", true, 0},
		{"disabled restore", "", false, 0},
		{"torn", "", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(t.TempDir())
			t.Setenv("BGE_TEST_CACHE_REPORT", "1")
			t.Setenv("BGE_TEST_CACHE_MODE", tc.mode)
			for _, name := range []string{"rules.jsonl", prefixFile, "checkpoint.json"} {
				if tc.name == "journal only" && name != "rules.jsonl" || tc.name == "absent index" && name == prefixFile {
					continue
				}
				b := readFile(t, src, name)
				if tc.name == "torn" && name == "rules.jsonl" {
					b = append(b, "torn"...)
				}
				writeTest(t, dir, name, b)
			}
			h := hooks()
			var count int64
			if tc.name != "disabled restore" {
				h.Restore = func(_, at Record, _ []byte) error {
					if tc.name == "declined" {
						return ErrPinned
					}
					count = at.Step.Seq
					return nil
				}
			}
			h.Replay = func(r Record) error {
				count++
				if r.Step.Seq != count {
					return ErrPinned
				}
				return nil
			}
			x := openTest(t, dir, h)
			if count != 3 {
				t.Fatal("wrong replay")
			}
			checkRetry(t, x, c)
			checkRetry(t, x, d)
			noReport(t)
			closeTest(t, x)
			if tc.name == "torn" {
				expectReport(t, 2, end, 1, tc.restored, 3-tc.restored, 3, 0, 0, 0)
			} else if tc.hit {
				expectReport(t, 2, end, 1, tc.restored, 3-tc.restored, 1, 0, 0, 0)
			} else {
				expectReport(t, 0, 0, 4, tc.restored, 3-tc.restored, 1, 0, 0, 0)
			}
			if err := os.Remove(reportFile); err != nil {
				t.Fatal(err)
			}
			closeTest(t, x)
			noReport(t)
		})
	}
}

func TestCacheObservationSyncs(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("BGE_TEST_CACHE_MODE", "")
	t.Setenv("BGE_TEST_CACHE_REPORT", "1")
	dir := t.TempDir()
	s := openTest(t, dir, hooks())
	a, b, c, _ := fixture(t)
	appendTest(t, s, a, b, c)
	if err := s.Append(c); err != ErrDuplicate {
		t.Fatal("duplicate accepted")
	}
	checkpointTest(t, s, "one")
	if err := os.Remove(filepath.Join(dir, "checkpoint.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "checkpoint.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Checkpoint([]byte("failed replace")); err != ErrStore {
		t.Fatal("replacement succeeded")
	}
	noReport(t)
	closeTest(t, s)
	// Even the failed replacement successfully synced both temporary files.
	expectReport(t, 0, 0, 0, 0, 0, 1, 3, 2, 2)
}

func TestCacheObservationFailures(t *testing.T) {
	t.Setenv("BGE_TEST_CACHE_MODE", "")
	t.Setenv("BGE_TEST_CACHE_REPORT", "1")
	for _, name := range []string{"open", "pinned", "close", "collision", "no selector", "bad mode", "inside store"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(t.TempDir())
			switch name {
			case "open":
				writeTest(t, dir, "rules.jsonl", []byte("bad\n"))
				if got, err := Open(dir, "m1", hooks()); err != ErrStore || got != nil {
					t.Fatal("bad log accepted")
				}
			case "pinned":
				t.Setenv("BGE_TEST_CACHE_REPORT", "")
				s := openTest(t, dir, hooks())
				a, _, _, _ := fixture(t)
				appendTest(t, s, a)
				checkpointTest(t, s, "one")
				closeTest(t, s)
				t.Setenv("BGE_TEST_CACHE_REPORT", "1")
				t.Setenv("BGE_TEST_CACHE_MODE", "wrong-pin")
				h := hooks()
				h.CheckPins = func(Pins) error { return ErrPinned }
				h.Restore = func(Record, Record, []byte) error { t.Fatal("pin bypass"); return nil }
				if got, err := Open(dir, "m1", h); err != ErrPinned || got != nil {
					t.Fatal("real pin mismatch accepted")
				}
			case "close":
				s := openTest(t, dir, hooks())
				if s.log.Close() != nil || s.Close() != ErrStore {
					t.Fatal("close failure not observed")
				}
				closeTest(t, s)
			case "collision":
				writeTest(t, ".", reportFile, []byte("previous"))
				closeTest(t, openTest(t, dir, hooks()))
				if string(readFile(t, ".", reportFile)) != "previous" {
					t.Fatal("collision overwritten")
				}
				return
			case "no selector":
				t.Setenv("BGE_TEST_CACHE_REPORT", "0")
			case "bad mode":
				t.Setenv("BGE_TEST_CACHE_MODE", "invalid")
			case "inside store":
				t.Chdir(dir)
			}
			if name == "inside store" || name == "no selector" || name == "bad mode" {
				closeTest(t, openTest(t, dir, hooks()))
			}
			noReport(t)
		})
	}
}
