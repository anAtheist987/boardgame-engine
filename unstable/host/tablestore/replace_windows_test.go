package tablestore

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSharingViolationFreezesStore(t *testing.T) {
	root := t.TempDir()
	s := openStore(t, root)
	save(t, s, []byte("prior"))
	// A normal Windows read handle allows other readers but denies deletion.
	f, err := os.Open(filepath.Join(root, namespace, filename))
	if err != nil {
		t.Fatal(err)
	}
	err = s.SaveSync([]byte("new"))
	if closeErr := f.Close(); closeErr != nil || err != errStore {
		t.Fatal("expected sanitized replacement failure")
	}
	checkFailed(t, s)
	checkLoad(t, openStore(t, root), []byte("prior"))
}
