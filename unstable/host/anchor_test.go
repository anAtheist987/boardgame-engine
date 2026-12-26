//go:build bge_test

package host

import (
	"crypto/sha256"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/kernel/wire"
)

type fileStamp struct {
	Hash     [32]byte
	Modified time.Time
}

// Compare contents, modification times and the set of files. Never report a
// match path or file body on failure. The root is a disposable t.TempDir.
func cloneFiles(t *testing.T, root string) map[string]fileStamp {
	t.Helper()
	files := make(map[string]fileStamp)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || strings.HasSuffix(d.Name(), ".lock") {
			return nil
		}
		stat, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[path] = fileStamp{sha256.Sum256(data), stat.ModTime()}
		return nil
	})
	if err != nil {
		t.Fatal("could not inspect disposable clone")
	}
	return files
}

func TestCloneReadOnlyRecovery(t *testing.T) {
	p := &sampleProvider{}
	dir := sampleSetup(t, p, true)
	baseline := cloneFiles(t, dir)
	s := sampleServer(t, dir, p)
	for _, id := range [][2]string{{"unknown", "A"}, {"m1", "unknown"}, {"m1", "../B"}} {
		if _, err := s.TestResample(id[0], id[1], [32]byte{}); err == nil {
			t.Fatal("accepted wrong identity")
		}
	}
	g := principal(t, s)
	if _, err := s.TestResample("m1", "A", [32]byte{}); err == nil {
		t.Fatal("accepted active grant")
	}
	s.Revoke(g)
	if p.calls != 0 {
		t.Fatal("called sampler before permission")
	}
	s.Close()
	if !reflect.DeepEqual(baseline, cloneFiles(t, dir)) {
		t.Fatal("failed request wrote to store")
	}
	s = sampleServer(t, dir, p)
	if _, err := s.TestResample("m1", "A", [32]byte{5}); err != nil {
		t.Fatal(err)
	}
	expected := sampleDigest(t, s)
	s.Close()
	anchored := cloneFiles(t, dir)
	if len(anchored) != len(baseline)+1 {
		t.Fatal("unexpected extra clone files")
	}
	for path, old := range baseline {
		if anchored[path] != old {
			t.Fatal("sampling rewrote an existing file")
		}
	}
	for range 2 {
		s = sampleServer(t, dir, p)
		h := s.Handler(principal(t, s))
		for range 3 {
			view := h(t.Context(), wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"})
			if !view.OK || !reflect.DeepEqual(sampleDigest(t, s), expected) {
				t.Fatal("repeated read drifted")
			}
		}
		r := newRequest()
		r.Config.Seats = []string{"A", "B"}
		if retry := h(t.Context(), r); !retry.OK || !retry.Replayed {
			t.Fatal("lost historical receipt")
		}
		s.Close()
		if !reflect.DeepEqual(anchored, cloneFiles(t, dir)) {
			t.Fatal("read or replay wrote to clone")
		}
	}
	if p.calls != 3 {
		t.Fatal("expected one sample per recovery")
	}
}

func TestCloneAnchorValidation(t *testing.T) {
	p := &sampleProvider{}
	dir := sampleSetup(t, p, true)
	s := sampleServer(t, dir, p)
	if _, err := s.TestResample("m1", "A", [32]byte{11}); err != nil {
		t.Fatal(err)
	}
	m := s.slot("m1")
	a := *m.hooks.anchor
	path := filepath.Join(m.dir, anchorDir, anchorFile)
	s.Close()
	for _, name := range []string{"malformed", "checksum", "missing", "duplicate", "foreign", "seat", "seq", "hash", "prefix", "effective", "seed", "witness", "hook-drift", "hook-absent"} {
		t.Run(name, func(t *testing.T) {
			invalid := a
			var injected sampleProvider
			switch name {
			case "foreign":
				invalid.Match = "m2"
			case "seat":
				invalid.Observer = "C"
			case "seq":
				invalid.Seq++
			case "hash":
				invalid.Original = a.Effective
			case "prefix":
				invalid.Prefix = a.Original
			case "effective":
				invalid.Effective = a.Original
			case "seed":
				invalid.Seed[0]++
			case "witness":
				invalid.Witness = a.Prefix
			case "hook-drift":
				injected.mode = "drift"
			case "hook-absent":
				injected.mode = "unsupported"
			}
			raw, err := encodeAnchor(invalid)
			if err != nil {
				t.Fatal("fixture")
			}
			switch name {
			case "malformed":
				raw = []byte("{")
			case "checksum":
				raw[len(raw)-3] ^= 1
			case "duplicate":
				extra := path + ".other"
				if os.WriteFile(extra, raw, 0600) != nil {
					t.Fatal("fixture")
				}
				defer os.Remove(extra)
			}
			if name == "missing" {
				if os.Remove(path) != nil {
					t.Fatal("fixture")
				}
			} else if os.WriteFile(path, raw, 0600) != nil {
				t.Fatal("fixture")
			}
			store := sampleServer(t, dir, &injected)
			defer store.Close()
			before := cloneFiles(t, dir)
			if _, err := store.TestDigest("m1"); err == nil {
				t.Fatal("accepted invalid anchor")
			}
			h := store.Handler(principal(t, store))
			r := h(t.Context(), wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"})
			if r.OK || r.Data != nil || r.Rev != 0 || r.ExitCode() != 1 {
				t.Fatal("published invalid recovery")
			}
			if !reflect.DeepEqual(before, cloneFiles(t, dir)) {
				t.Fatal("repaired an invalid anchor silently")
			}
		})
	}
}
