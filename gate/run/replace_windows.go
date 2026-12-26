//go:build go1.25

package run

import (
	"os"
	"path/filepath"
)

// Root.Rename requests POSIX replacement on Windows. A reader retaining a
// delete-sharing handle may finish reading the old file after publication.
// All temporary files are created next to the destination.
func replacePrivate(src, dst string) error {
	dir := filepath.Dir(dst)
	if filepath.Dir(src) != dir {
		return invalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Rename(filepath.Base(src), filepath.Base(dst))
}
