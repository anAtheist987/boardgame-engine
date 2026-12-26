//go:build bge_test

package storage

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestTaggedCrashes(t *testing.T) {
	if n := len(os.Args); n >= 3 && os.Args[n-3] == "--" {
		point, dir := os.Args[n-2], os.Args[n-1]
		s := openTest(t, dir, hooks())
		if err := s.TestCrashAt(point); err != nil {
			t.Fatal(err)
		}
		if err := s.TestCrashAt("invalid"); err != ErrInvalid {
			t.Fatal("accepted unknown point")
		}
		_, b, _, _ := fixture(t)
		appendTest(t, s, b)
		if point == "checkpoint" || point == "cache-write" || point == "cache-replace" {
			if err := s.Checkpoint([]byte("new")); err != nil {
				t.Fatal(err)
			}
		}
		t.Fatal("armed crash did not exit")
	}
	for _, point := range []string{"append", "synced", "checkpoint", "cache-write", "cache-replace"} {
		t.Run(point, func(t *testing.T) {
			dir := t.TempDir()
			a, b, c, d := fixture(t)
			s := openTest(t, dir, hooks())
			appendTest(t, s, a)
			if err := s.Checkpoint([]byte("old")); err != nil {
				t.Fatal(err)
			}
			closeTest(t, s)
			old := readFile(t, dir, "checkpoint.json")
			oldIndex := readFile(t, dir, prefixFile)
			prefix := readFile(t, dir, "rules.jsonl")
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(exe, "-test.run=^TestTaggedCrashes$", "--", point, dir)
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(), "BGE_TEST_CACHE_REPORT=1", "BGE_TEST_CACHE_MODE=")
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 86 {
				t.Fatalf("child: %v %s", err, out)
			}
			if _, err := os.Lstat(filepath.Join(cmd.Dir, reportFile)); !os.IsNotExist(err) {
				t.Fatal("crash emitted success report")
			}
			log := readFile(t, dir, "rules.jsonl")
			if !bytes.HasPrefix(log, prefix) || len(log) <= len(prefix) {
				t.Fatal("missing append or changed prefix")
			}
			suffix := log[len(prefix):]
			if (point == "append") == bytes.HasSuffix(suffix, []byte("\n")) {
				t.Error("wrong crash boundary")
			}
			if !bytes.Equal(old, readFile(t, dir, "checkpoint.json")) {
				t.Fatal("installed uncommitted checkpoint")
			}
			changed := !bytes.Equal(oldIndex, readFile(t, dir, prefixFile))
			if changed != (point == "cache-replace") || prefixHit(t, dir, "m1") == changed {
				t.Fatal("wrong cache generation or stale binding accepted")
			}
			if point == "cache-write" {
				files, err := filepath.Glob(filepath.Join(dir, ".rules-idx-*"))
				if err != nil || len(files) != 1 {
					t.Fatal("expected unfinished index")
				}
				got, err := os.ReadFile(files[0])
				if err != nil || len(got) == 0 || !bytes.HasPrefix(got, []byte(prefixVersion)) {
					t.Fatal("missing partial write")
				}
			}
			if point == "checkpoint" {
				temps, err := filepath.Glob(filepath.Join(dir, ".checkpoint-*"))
				if err != nil || len(temps) != 1 {
					t.Fatal("no temporary checkpoint", err)
				}
				temp, err := os.ReadFile(temps[0])
				if err != nil || !bytes.Contains(temp, []byte(`"payload":"bmV3"`)) {
					t.Fatal("incomplete temp checkpoint", err)
				}
			}
			h := hooks()
			restoreCount, replayCount := 0, 0
			h.Restore = func(_, at Record, data []byte) error {
				restoreCount++
				if at.Step.Seq != 1 || string(data) != "old" {
					t.Error("wrong boundary")
				}
				return nil
			}
			h.Replay = func(r Record) error {
				replayCount++
				if r.Step.Seq != 2 {
					t.Error("unexpected replay")
				}
				return nil
			}
			s = openTest(t, dir, h)
			if restoreCount != 1 {
				t.Fatal("missing restore")
			}
			if point == "append" {
				if _, found, err := s.Lookup(b.Request); err != nil || found || replayCount != 0 {
					t.Fatal("torn line visible", err)
				}
				evidence, err := filepath.Glob(filepath.Join(dir, "rules.torn-*"))
				if err != nil || len(evidence) != 1 || !bytes.Equal(readFile(t, dir, filepath.Base(evidence[0])), suffix) {
					t.Fatal("lost evidence", err)
				}
				appendTest(t, s, b)
			} else if replayCount != 1 {
				t.Fatal("synced line not replayed exactly once")
			}
			checkRetry(t, s, b)
			appendTest(t, s, c, d)
			closeTest(t, s)
			if bytes.Count(readFile(t, dir, "rules.jsonl"), []byte("\n")) != 4 {
				t.Fatal("lost or duplicated outcome")
			}
			checkRetry(t, openTest(t, dir, hooks()), d)
		})
	}
}
