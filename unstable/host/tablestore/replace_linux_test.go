package tablestore

import (
	"bytes"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
)

func TestShortWritePreservesSnapshot(t *testing.T) {
	// Constrain only a child test process. Force a real partial payload write.
	const child = "BGE_TABLESTORE_TEST_CHILD"
	if os.Getenv(child) != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestShortWritePreservesSnapshot$")
		cmd.Env = append(os.Environ(), child+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("short write test failed: %v %s", err, out)
		}
		return
	}
	root := t.TempDir()
	s := openStore(t, root)
	save(t, s, []byte("prior"))
	signal.Ignore(syscall.SIGXFSZ)
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 64, Max: 64}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSync(bytes.Repeat([]byte{1}, 1024)); err != errStore {
		t.Fatal("expected sanitized short write failure")
	}
	checkLoad(t, openStore(t, root), []byte("prior"))
}

func TestRefuseSnapshotSymlink(t *testing.T) {
	root := t.TempDir()
	s := openStore(t, root)
	save(t, s, []byte("prior"))
	current := filepath.Join(root, namespace, filename)
	if err := os.Rename(current, current+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(current+".old", current); err != nil {
		t.Fatal(err)
	}
	checkFailed(t, openStore(t, root))
}
