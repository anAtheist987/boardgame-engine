package storage

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const cleanFile = "rules.clean"

// Build the one accepted encoding from the *verified* journal. The marker
// never supplies an offset, an ID, a digest or any input to recovery.
func (s *Store) cleanBytes() []byte {
	f, ok := s.log.(*os.File)
	if !ok || s.head.end == 0 {
		return nil
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != s.head.end {
		return nil
	}
	id := fileID(f, info)
	if id == "" {
		return nil
	}
	body := fmt.Appendf(nil, "clean-v1 %s %s %d %s %s\n", verifierID, s.match, s.head.end, s.head.digest, id)
	return append(body, digest(body)+"\n"...)
}

func (s *Store) cleanMatch() bool {
	if s.observer.disabled() || s.observer.wrongPin() || s.observer.expectedVersion() != prefixVersion {
		return false
	}
	want := s.cleanBytes()
	if len(want) == 0 {
		return false
	}
	path := filepath.Join(s.dir, cleanFile)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(want)) {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	got, err := io.ReadAll(io.LimitReader(f, int64(len(want)+1)))
	return err == nil && bytes.Equal(got, want)
}

// Best effort, after closing the synced handle but before unlocking. Even
// the rename need not be durable. Never truncate a pre-existing path.
func (s *Store) markClean(data []byte) {
	f, err := os.CreateTemp(s.dir, ".clean-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	s.crash.duringWrite("marker-write", f, data)
	n, err := f.Write(data)
	if f.Close() != nil || err != nil || n != len(data) {
		return
	}
	if os.Rename(f.Name(), filepath.Join(s.dir, cleanFile)) == nil {
		s.crash.at("marked")
	}
}
