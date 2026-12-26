//go:build !bge_test

package storage

import (
	"os"
	"testing"
)

func TestProductionIgnoresCacheControls(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("BGE_TEST_CACHE_REPORT", "1")
	t.Setenv("BGE_TEST_CACHE_MODE", "wrong-pin")
	dir := t.TempDir()
	a, _, _, _ := fixture(t)
	s := openTest(t, dir, hooks())
	appendTest(t, s, a)
	checkpointTest(t, s, "one")
	closeTest(t, s)
	h := hooks()
	h.Restore = func(_, at Record, _ []byte) error {
		if at.Step.Seq != 1 {
			t.Fatal("unexpected restore")
		}
		return nil
	}
	h.Replay = func(Record) error { t.Fatal("missing restore"); return nil }
	s = openTest(t, dir, h)
	if s.observer.disabled() || s.observer.wrongPin() || s.observer.expectedVersion() != prefixVersion {
		t.Fatal("active production selector")
	}
	closeTest(t, s)
	if _, err := os.Lstat("bge-cache-report.json"); !os.IsNotExist(err) {
		t.Fatal("unexpected production evidence")
	}
}
