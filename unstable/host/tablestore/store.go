// Package tablestore persists one opaque table snapshot under the host's
// exclusive match lock. Callers must serialize all operations under that lock.
package tablestore

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
)

const (
	namespace = "table"
	filename  = "snapshot"
	magic     = "BGETBL01"
)

var errStore = errors.New("table snapshot unavailable")

// Store belongs to one locked match. Discard it after a storage error.
type Store struct {
	dir         string
	initialized bool
	failed      bool
}

// Open binds an existing private match directory. Load verifies its contents.
func Open(dir string) (*Store, error) {
	if dir == "" {
		return nil, errStore
	}
	root, err := filepath.Abs(dir)
	if err != nil || !directory(root) {
		return nil, errStore
	}
	path := filepath.Join(root, namespace)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return &Store{dir: path}, nil
	}
	if err != nil || !info.IsDir() {
		return nil, errStore
	}
	return &Store{dir: path, initialized: true}, nil
}

func directory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

// Load returns a detached snapshot, or nil on first use. Never recover from
// staging files, even if one contains a complete, valid snapshot.
func (s *Store) Load() ([]byte, error) {
	if s == nil || s.dir == "" || s.failed {
		return nil, errStore
	}
	info, err := os.Lstat(s.dir)
	if !s.initialized && os.IsNotExist(err) && directory(filepath.Dir(s.dir)) {
		return nil, nil
	}
	s.failed = true
	if err != nil || !info.IsDir() {
		return nil, errStore
	}
	path := filepath.Join(s.dir, filename)
	info, err = os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errStore
	}
	raw, err := os.ReadFile(path)
	const header = len(magic) + sha256.Size
	if err != nil || len(raw) <= header || string(raw[:len(magic)]) != magic {
		return nil, errStore
	}
	data := raw[header:]
	sum := sha256.Sum256(data)
	if !bytes.Equal(raw[len(magic):header], sum[:]) {
		return nil, errStore
	}
	s.initialized = true
	s.failed = false
	return data, nil
}

// SaveSync installs a nonempty snapshot. Any uncertainty during publication
// disables this handle until the host reopens and recovers under lock.
func (s *Store) SaveSync(data []byte) error {
	if len(data) == 0 {
		return errStore
	}
	// Even a direct save must not silently overwrite damaged state.
	if _, err := s.Load(); err != nil {
		return errStore
	}
	dir := s.dir
	if !s.initialized {
		// Publish the directory with its first complete file. Its presence
		// distinguishes a lost snapshot from an unused store on reopen.
		var err error
		dir, err = os.MkdirTemp(filepath.Dir(s.dir), ".table-*")
		if err != nil {
			return errStore
		}
		defer os.Remove(dir)
		defer os.Remove(filepath.Join(dir, filename))
	}

	f, err := os.CreateTemp(dir, ".snapshot-*")
	if err != nil {
		return errStore
	}
	defer os.Remove(f.Name())
	sum := sha256.Sum256(data)
	_, err = f.Write(append([]byte(magic), sum[:]...))
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return errStore
	}

	s.failed = true
	if !replace(f.Name(), filepath.Join(dir, filename)) {
		return errStore
	}
	if !s.initialized && !replace(dir, s.dir) {
		return errStore
	}
	s.initialized = true
	s.failed = false
	return nil
}
