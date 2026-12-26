package storage

import (
	"path/filepath"
	"testing"
)

func TestLockLifetime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.lock")
	f, err := lock(path)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := lock(path); err != ErrLocked || other != nil {
		t.Fatal("second owner", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := lock(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}
