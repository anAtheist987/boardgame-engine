//go:build unix

package host

import (
	"os"
	"path/filepath"
)

func ensureConfirmationDir(dir string) error {
	return prepareSlot(dir, func(parent string) error {
		d, err := os.Open(parent)
		if err != nil {
			return err
		}
		err = d.Sync()
		if closeErr := d.Close(); err == nil {
			err = closeErr
		}
		return err
	})
}

// Retry the parent sync even on an existing directory. A previous sync
// may have failed after mkdir, leaving an entry that is not yet durable.
func prepareSlot(dir string, syncParent func(string) error) error {
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return ErrStore
	}
	// Restoring a store with CopyFS may broaden the slot mode. Restrict
	// the enclosing directory before opening any copied packet.
	if info.Mode().Perm()&0077 != 0 {
		if os.Chmod(dir, 0700) != nil {
			return ErrStore
		}
	}
	return syncParent(filepath.Dir(dir))
}
