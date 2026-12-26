package remote

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestFetchOneFile(t *testing.T) {
	root := t.TempDir()
	ssh := filepath.Join(root, "ssh")
	put(t, ssh, "#!/bin/bash\nexec bash -c \"${!#}\"\n")
	if err := os.Chmod(ssh, 0700); err != nil {
		t.Fatal(err)
	}
	job := filepath.Join(root, "sample")
	for name, body := range map[string]string{"commit": testSHA + "\n", "exit": "0\n", "log": "done\n", "out/part-1.gz": "first", "out/part-2.gz": "second", "out/dir/item": "other"} {
		put(t, filepath.Join(job, name), body)
	}
	if err := os.Symlink("part-1.gz", filepath.Join(job, "out/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(job, "out/part-2.gz"), filepath.Join(job, "hard")); err != nil {
		t.Fatal(err)
	}
	fetch := func(dest, file string) int {
		t.Helper()
		var buf bytes.Buffer
		rc := RunCLI([]string{"--host", "local.invalid", "--ssh", ssh, "--runs-root", root, "fetch", "sample", dest, "--file", file}, &buf, &buf)
		if rc != 0 {
			t.Log(buf.String())
		}
		return rc
	}
	dest := filepath.Join(root, "retrieved")
	for _, file := range []string{"", "../log", "dir", "dir/item", "link", "part-2.gz", "missing", "--files-from", "part-1.gz;echo", "NUL"} {
		if fetch(dest, file) == 0 {
			t.Fatal(file)
		}
		if _, err := os.Lstat(dest); !os.IsNotExist(err) {
			t.Fatal("published invalid selection")
		}
	}
	if fetch(dest, "part-1.gz") != 0 {
		t.Fatal("fetch")
	}
	names, err := os.ReadDir(filepath.Join(dest, "out"))
	b, e := os.ReadFile(filepath.Join(dest, "out/part-1.gz"))
	if err != nil || e != nil || len(names) != 1 || string(b) != "first" {
		t.Fatal("selection")
	}
	if fetch(dest, "part-2.gz") == 0 {
		t.Fatal("overwrote prior selection")
	}
	// Simulate an old or uncooperative source returning extra artifacts
	// despite a successful SSH exit and valid run metadata.
	put(t, ssh, "#!/bin/bash\ntar -C '"+job+"' -cf - --no-recursion -- out log commit exit out/part-1.gz out/part-2.gz\n")
	dest = filepath.Join(root, "unexpected")
	if fetch(dest, "part-1.gz") == 0 {
		t.Fatal("accepted extra output")
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatal("published extra output")
	}
}

func TestLeafHeaderLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int64
	}{{"log", 65537}, {"out/part", maxLeaf + 1}, {"out/other", 1}} {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		if err := tw.WriteHeader(&tar.Header{Name: tc.name, Mode: 0600, Size: tc.size}); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if extractSelected(&b, dir, maxArchive, 5, "part") == nil {
			t.Fatal("accepted invalid header")
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatal("materialized rejected data")
		}
	}
}
