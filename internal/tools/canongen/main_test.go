package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestCurrent(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	got, err := os.ReadFile(filepath.Join(root, output))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, generate(root)) {
		t.Fatal("stale canon-v1 encoders: run go run ./internal/tools/canongen at module root")
	}
}
