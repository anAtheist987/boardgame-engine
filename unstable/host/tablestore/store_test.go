package tablestore

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func openStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func save(t *testing.T, s *Store, data []byte) {
	t.Helper()
	if err := s.SaveSync(data); err != nil {
		t.Fatal(err)
	}
}

func checkLoad(t *testing.T, s *Store, want []byte) []byte {
	t.Helper()
	got, err := s.Load()
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("load mismatch (error %v)", err)
	}
	return got
}

func checkFailed(t *testing.T, s *Store) {
	t.Helper()
	if data, err := s.Load(); data != nil || err != errStore {
		t.Fatal("load did not fail closed")
	}
	if err := s.SaveSync([]byte("replacement")); err != errStore {
		t.Fatal("save did not fail closed")
	}
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRoundTrip(t *testing.T) {
	root := t.TempDir()
	journal := filepath.Join(root, "rules.jsonl")
	writeFile(t, journal, []byte("untouched"))
	s := openStore(t, root)
	checkLoad(t, s, nil)
	if err := s.SaveSync(nil); err != errStore {
		t.Fatal("accepted an empty first snapshot")
	}
	checkLoad(t, openStore(t, root), nil)
	input := bytes.Repeat([]byte{0, 1, 255, '\n'}, 16385)
	want := bytes.Clone(input)
	save(t, s, input)
	input[0]++
	got := checkLoad(t, s, want)
	got[1]++
	checkLoad(t, s, want)
	s = openStore(t, root)
	checkLoad(t, s, want)
	if err := s.SaveSync([]byte{}); err != errStore {
		t.Fatal("accepted empty replacement")
	}
	checkLoad(t, s, want)
	save(t, s, []byte{0})
	checkLoad(t, openStore(t, root), []byte{0})
	if b, err := os.ReadFile(journal); err != nil || string(b) != "untouched" {
		t.Fatal("changed the rules journal")
	}
	dir := filepath.Join(root, namespace)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != filename {
		t.Fatal("expected exactly one snapshot")
	}
	if runtime.GOOS != "windows" {
		for _, path := range []string{dir, filepath.Join(dir, filename)} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0077 != 0 {
				t.Fatal("expected private permissions")
			}
		}
	}
}

func TestRecoveryIgnoresStaging(t *testing.T) {
	root := t.TempDir()
	abandoned := filepath.Join(root, ".table-123")
	if err := os.Mkdir(abandoned, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(abandoned, filename), []byte("interrupted"))
	s := openStore(t, root)
	checkLoad(t, s, nil)
	save(t, s, []byte("older"))
	dir := filepath.Join(root, namespace)
	current := filepath.Join(dir, filename)
	old, err := os.ReadFile(current)
	if err != nil {
		t.Fatal(err)
	}
	save(t, s, []byte("current"))
	writeFile(t, filepath.Join(dir, ".snapshot-123"), old)
	writeFile(t, filepath.Join(dir, ".snapshot-456"), old[:3])
	checkLoad(t, openStore(t, root), []byte("current"))
	if err := os.Remove(current); err != nil {
		t.Fatal(err)
	}
	checkFailed(t, s)
	checkFailed(t, openStore(t, root))
}

func TestCorruption(t *testing.T) {
	root := t.TempDir()
	save(t, openStore(t, root), []byte("payload"))
	path := filepath.Join(root, namespace, filename)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	checkDamage := func(b []byte) {
		t.Helper()
		writeFile(t, path, b)
		s := openStore(t, root)
		if err := s.SaveSync([]byte("new")); err != errStore {
			t.Fatal("overwrote corruption on direct save")
		}
		checkFailed(t, openStore(t, root))
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(b, after) {
			t.Fatal("changed damaged snapshot")
		}
	}
	for _, n := range []int{0, 1, len(magic) + sha256.Size, len(good) - 1} {
		checkDamage(good[:n])
	}
	for _, i := range []int{0, len(magic), len(good) - 1} {
		b := bytes.Clone(good)
		b[i] ^= 1
		checkDamage(b)
	}
	checkDamage(append(bytes.Clone(good), 0))
	empty := sha256.Sum256(nil)
	checkDamage(append([]byte(magic), empty[:]...))
}

func TestBadPaths(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, namespace)
	writeFile(t, path, []byte("wrong type"))
	for _, dir := range []string{"", path, root, filepath.Join(root, "private-canary")} {
		if s, err := Open(dir); s != nil || err != errStore {
			t.Fatal("expected a sanitized open error")
		}
	}
	checkFailed(t, new(Store))
	s := openStore(t, t.TempDir())
	if err := os.MkdirAll(filepath.Join(s.dir, filename), 0700); err != nil {
		t.Fatal(err)
	}
	checkFailed(t, s)
}

func TestDirectoryLoss(t *testing.T) {
	root := t.TempDir()
	s := openStore(t, root)
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	checkFailed(t, s)

	root = t.TempDir()
	s = openStore(t, root)
	save(t, s, []byte("prior"))
	if err := os.Rename(s.dir, filepath.Join(root, "displaced")); err != nil {
		t.Fatal(err)
	}
	checkFailed(t, s)
}
