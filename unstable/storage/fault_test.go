package storage

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// Test-only file wrappers fail on the real write path. Production has no
// environment variables, hook callbacks or switches for fault injection.
type shortWrite struct{ journal }

func (f shortWrite) Write(b []byte) (int, error) {
	n, err := f.journal.Write(b[:len(b)/2])
	if err != nil {
		return n, err
	}
	return n, io.ErrShortWrite
}

type syncFailure struct{ journal }

func (syncFailure) Sync() error { return io.ErrUnexpectedEOF }

type crashAfterSync struct{ journal }

func (f crashAfterSync) Sync() error {
	if err := f.journal.Sync(); err != nil {
		return err
	}
	os.Exit(37) // process dies before returning to Append or closing its lock
	return nil
}

// Run this test binary as a competing writer, then as a crashing writer.
func TestProcessBoundary(t *testing.T) {
	if n := len(os.Args); n >= 3 && os.Args[n-3] == "--" {
		mode, dir := os.Args[n-2], os.Args[n-1]
		if mode == "locked" {
			if other, err := Open(dir, "m1", hooks()); other != nil || err != ErrLocked {
				t.Fatal("competing process acquired match", err)
			}
			return
		}
		if mode != "crash" {
			t.Fatal("unknown child mode")
		}
		s := openTest(t, dir, hooks())
		_, b, _, _ := fixture(t)
		s.log = crashAfterSync{s.log}
		t.Fatal("crash hook did not exit", s.Append(b))
	}
	dir := t.TempDir()
	s := openTest(t, dir, hooks())
	a, b, c, d := fixture(t)
	appendTest(t, s, a)
	run := func(mode string, code int) {
		t.Helper()
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "-test.run=^TestProcessBoundary$", "--", mode, dir)
		out, err := cmd.CombinedOutput()
		var ex *exec.ExitError
		if err == nil && code == 0 || errors.As(err, &ex) && ex.ExitCode() == code {
			return
		}
		t.Fatalf("child %s: %v %s", mode, err, out)
	}
	run("locked", 0)
	closeTest(t, s)
	run("crash", 37)
	s = openTest(t, dir, hooks())
	checkRetry(t, s, b)
	if err := s.Append(b); err != ErrDuplicate {
		t.Error("second outcome", err)
	}
	appendTest(t, s, c, d)
	if bytes.Count(readFile(t, dir, "rules.jsonl"), []byte("\n")) != 4 {
		t.Error("lost or duplicated synced outcome")
	}
}

func TestUncertainIO(t *testing.T) {
	for _, partial := range []bool{true, false} {
		name := "sync"
		if partial {
			name = "short-write"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			a, b, c, d := fixture(t)
			s := openTest(t, dir, hooks())
			appendTest(t, s, a)
			prefix := readFile(t, dir, "rules.jsonl")
			if partial {
				s.log = shortWrite{s.log}
			} else {
				s.log = syncFailure{s.log}
			}
			if err := s.Append(b); err != ErrUnknown {
				t.Fatal("uncertain append", err)
			}
			if s.seq != 1 || len(s.offsets) != 1 || len(s.dedupe) != 1 {
				t.Fatal("published before successful sync")
			}
			if _, found, err := s.Lookup(a.Request); found || err != ErrUnknown {
				t.Error("lookup during uncertainty", err)
			}
			if _, err := s.Read(0); err != ErrUnknown {
				t.Error("read during uncertainty", err)
			}
			if _, err := s.Rows("A"); err != ErrUnknown {
				t.Error("rows during uncertainty", err)
			}
			if err := s.Checkpoint([]byte("bad")); err != ErrUnknown {
				t.Error("checkpoint during uncertainty", err)
			}
			if err := s.Append(c); err != ErrUnknown {
				t.Error("append during uncertainty", err)
			}
			closeTest(t, s)
			before := readFile(t, dir, "rules.jsonl")
			s = openTest(t, dir, hooks())
			checkRetry(t, s, a)
			if partial {
				if _, found, err := s.Lookup(b.Request); found || err != nil {
					t.Error("torn write reserved an ID", err)
				}
				if !bytes.Equal(readFile(t, dir, "rules.jsonl"), prefix) {
					t.Fatal("prefix changed")
				}
				files, err := filepath.Glob(filepath.Join(dir, "rules.torn-*"))
				if err != nil || len(files) != 1 {
					t.Fatal("missing evidence", err)
				}
				if !bytes.Equal(readFile(t, dir, filepath.Base(files[0])), before[len(prefix):]) {
					t.Error("wrong evidence")
				}
				appendTest(t, s, b)
			} else {
				checkRetry(t, s, b)
				if !bytes.Equal(readFile(t, dir, "rules.jsonl"), before) {
					t.Error("changed complete line")
				}
			}
			appendTest(t, s, c, d)
			closeTest(t, s)
			checkRetry(t, openTest(t, dir, hooks()), d)
		})
	}
}

func TestTornCreation(t *testing.T) {
	dir := t.TempDir()
	a, _, _, _ := fixture(t)
	b, err := encode(a, "")
	if err != nil {
		t.Fatal(err)
	}
	// Even valid JSON without the commit delimiter is a torn suffix.
	writeTest(t, dir, "rules.jsonl", b)
	s := openTest(t, dir, hooks())
	if _, found, err := s.Lookup(a.Request); found || err != nil {
		t.Fatal("unterminated creation accepted")
	}
	appendTest(t, s, a)
	closeTest(t, s)
	checkRetry(t, openTest(t, dir, hooks()), a)
}

func TestReplacementFailure(t *testing.T) {
	dir := t.TempDir()
	a, b, c, _ := fixture(t)
	s := openTest(t, dir, hooks())
	appendTest(t, s, a, b)
	dst := filepath.Join(dir, "checkpoint.json")
	// Same-directory atomic rename cannot replace a directory with a file.
	if err := os.Mkdir(dst, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Checkpoint([]byte("bad")); err != ErrStore {
		t.Fatal("replacement error hidden", err)
	}
	if matches, err := filepath.Glob(filepath.Join(dir, ".checkpoint-*")); err != nil || len(matches) != 0 {
		t.Error("temporary files left behind", err)
	}
	appendTest(t, s, c)
	closeTest(t, s)
	h := hooks()
	h.Restore = func(Record, Record, []byte) error { t.Fatal("invalid restore"); return nil }
	s = openTest(t, dir, h)
	checkRetry(t, s, b)
	checkRetry(t, s, c)
}

func TestPrivateFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "match")
	s := openTest(t, dir, hooks())
	a, _, _, _ := fixture(t)
	appendTest(t, s, a)
	if err := s.Checkpoint([]byte("opaque")); err != nil {
		t.Fatal(err)
	}
	closeTest(t, s)
	for _, name := range []string{"", "rules.lock", "rules.jsonl", "checkpoint.json"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS == "linux" && info.Mode().Perm()&0077 != 0 {
			t.Error("not private", name)
		}
	}
}

func writeTest(t *testing.T, dir, name string, b []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
		t.Fatal(err)
	}
}
