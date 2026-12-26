package run

import (
	"context"
	"os"
	"syscall"
	"testing"
)

func testGuard([]string) error { return invalid }

// WMI launches the worker outside the submitter tree on Windows.
func armAdoption(*testing.T) func(int, string, int) { return func(int, string, int) {} }
func armWorkerLoss(*testing.T) func(*store) error {
	return func(s *store) error { return terminate(s.j.Worker) }
}
func hasConsole() bool {
	h, _, _ := kernel.NewProc("GetConsoleWindow").Call()
	return h != 0
}
func TestNoConsole(t *testing.T) {
	c := Command(context.Background(), "unused")
	a := c.SysProcAttr
	if a == nil || !a.HideWindow || a.CreationFlags&0x08000000 == 0 || workerFlags&0x08000000 == 0 || workerFlags&syscall.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Fatal("missing windowless creation flags")
	}
}
func TestPrivate(t *testing.T) {
	dir := root(t)
	must(t, makeRoot(dir))
	must(t, privateRoot(dir))
	sub := join(dir, "child")
	must(t, os.Mkdir(sub, 0700))
	must(t, private(sub, true))
	refused(t, privateRoot(sub))
	path := join(sub, "file")
	must(t, save(path, "value"))
	must(t, private(path, false))
	must(t, os.Link(path, join(sub, "link")))
	refused(t, private(path, false))
	refused(t, privateRoot(t.TempDir()))
}

func TestLockFile(t *testing.T) {
	dir := join(t.TempDir(), "run")
	must(t, makeRoot(dir))
	for range 2 {
		unlock, err := tryLock(dir)
		must(t, err)
		again, err := tryLock(dir)
		if again != nil {
			again()
		}
		unlock()
		if err != busy {
			t.Fatal("expected exclusive lock", err)
		}
		path := join(dir, "lock")
		must(t, private(path, false))
		st, err := os.Stat(path)
		must(t, err)
		if st.Size() != 0 {
			t.Fatalf("lock size %d", st.Size())
		}
	}
}
