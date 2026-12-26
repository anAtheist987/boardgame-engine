//go:build bge_test

package storage

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

func TestMarkerCrashes(t *testing.T) {
	a, b, _, _ := fixture(t)
	if len(os.Args) > 3 && os.Args[len(os.Args)-3] == "--" {
		point, dir := os.Args[len(os.Args)-2], os.Args[len(os.Args)-1]
		s := openTest(t, dir, hooks())
		if !s.marked || s.TestCrashAt(point) != nil {
			t.Fatal("arm")
		}
		appendTest(t, s, b)
		if err := s.SaveHead(2, func() ([]byte, error) { return []byte("new"), nil }); err != nil {
			t.Fatal(err)
		}
		closeTest(t, s)
		t.Fatal("missing crash")
	}
	for _, point := range []string{"before-append", "append", "written", "synced", "head-write", "checkpoint", "cache-write", "cache-replace", "head-replace", "marker-write", "marked"} {
		t.Run(point, func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, hooks())
			appendTest(t, s, a)
			checkpointTest(t, s, "old")
			closeTest(t, s)
			cmd := exec.Command(os.Args[0], "-test.run=^TestMarkerCrashes$", "--", point, dir)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 86 {
				t.Fatalf("child %v %s", err, out)
			}
			h := hooks()
			h.Restore = func(_, at Record, p []byte) error {
				if at.Step.Seq == 1 && string(p) == "old" || at.Step.Seq == 2 && string(p) == "new" {
					return nil
				}
				t.Fatal("bad snapshot")
				return nil
			}
			s = openTest(t, dir, h)
			newHead := point == "head-replace" || point == "marked" || point == "marker-write"
			if (s.observer.report.RestoredSeq == 2) != newHead || s.observer.report.RestoredSeq == 0 {
				t.Fatal("wrong generation")
			}
			hit := point == "before-append" || point == "marked"
			if s.marked != hit || (s.observer.report.OpenSyncs == 0) != hit {
				t.Fatal("wrong open barrier")
			}
			if point == "before-append" || point == "append" {
				appendTest(t, s, b)
			}
			checkRetry(t, s, b)
			if len(s.offsets) != 2 {
				t.Fatal("lost or duplicated write")
			}
		})
	}
}
