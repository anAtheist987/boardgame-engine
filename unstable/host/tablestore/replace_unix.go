//go:build unix

package tablestore

import (
	"os"
	"path/filepath"
)

// Both paths are siblings. Persist the directory entry after atomic rename.
func replace(from, to string) bool {
	parent, err := os.Open(filepath.Dir(to))
	if err != nil {
		return false
	}
	ok := os.Rename(from, to) == nil && parent.Sync() == nil
	return parent.Close() == nil && ok
}
