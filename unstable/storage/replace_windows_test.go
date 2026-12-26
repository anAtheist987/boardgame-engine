package storage

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestLockedDestinationPreservesPreviousCheckpoint(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, hooks())
	a, b, _, _ := fixture(t)
	appendTest(t, s, a)
	if err := s.Checkpoint([]byte("old")); err != nil {
		t.Fatal(err)
	}
	old := readFile(t, dir, "checkpoint.json")
	appendTest(t, s, b)
	// An open handle without FILE_SHARE_DELETE blocks MoveFileExW.
	f, err := os.Open(filepath.Join(dir, "checkpoint.json"))
	if err != nil {
		t.Fatal(err)
	}
	err = s.Checkpoint([]byte("new"))
	if errClose := f.Close(); errClose != nil {
		t.Fatal(errClose)
	}
	if err != ErrStore || !bytes.Equal(old, readFile(t, dir, "checkpoint.json")) {
		t.Fatal("old checkpoint lost", err)
	}
	closeTest(t, s)
	restored, replayed := false, false
	h := hooks()
	h.Restore = func(_, at Record, payload []byte) error {
		restored = string(payload) == "old" && at.Step.Seq == 1
		return nil
	}
	h.Replay = func(r Record) error { replayed = restored && r.Step.Seq == 2; return nil }
	checkRetry(t, openTest(t, dir, h), b)
	if !restored || !replayed {
		t.Error("recovery did not restore previous checkpoint and replay suffix")
	}
}
