//go:build unix

package host

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfirmationParentSync(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "confirmation-slot")
	for range 2 {
		checked := false
		err := prepareSlot(dir, func(path string) error {
			if path != parent {
				t.Fatal("wrong sync target")
			}
			if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
				t.Fatal("sync before creation")
			}
			checked = true
			return ErrStore
		})
		if !checked || err != ErrStore {
			t.Fatal("missing parent sync or ignored failure")
		}
	}
	if err := ensureConfirmationDir(dir); err != nil {
		t.Fatal(err)
	}
}
func TestConfirmationPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "confirmation-slot")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := ensureConfirmationDir(dir); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("accepted shared private directory")
	}
}
