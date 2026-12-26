package host

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func TestSuspendedCloseLeavesNoEvidenceOfCleanShutdown(t *testing.T) {
	s := openServer(t, t.TempDir())
	p := &probeEngine{onPublish: func() error { return errors.New("lost publication") }}
	if s.Register(probeFactory(p)) != nil {
		t.Fatal("registration")
	}
	r := s.Handler(principal(t, s))(t.Context(), newRequest())
	dir := s.slot("m1").dir
	if r.Reject == nil || r.Reject.Code != "OUTCOME_UNKNOWN" || s.Close() != nil {
		t.Fatal("publication failure")
	}
	for _, name := range []string{"checkpoint.json", "rules.clean", "rules.idx"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatal("suspended cache")
		}
	}
	if st, err := os.Stat(filepath.Join(dir, "rules.jsonl")); err != nil || st.Size() == 0 {
		t.Fatal("lost synced record")
	}
}

func TestCloseAtPublishedHead(t *testing.T) {
	f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
	before := phaseOK(t, f.owner, f.finish)
	dir := f.server.slot("m1").dir
	if f.server.Close() != nil {
		t.Fatal("close")
	}
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	journal := read("rules.jsonl")
	var cp struct{ Offset int }
	if json.Unmarshal(read("checkpoint.json"), &cp) != nil || cp.Offset != len(journal) {
		t.Fatal("not at head")
	}
	before.Replayed = true
	want, _ := wire.Canonical(before)
	for _, remove := range []bool{false, true} {
		if remove {
			for _, name := range []string{"rules.idx", "checkpoint.json", "rules.clean"} {
				if os.Remove(filepath.Join(dir, name)) != nil {
					t.Fatal("delete")
				}
			}
		}
		s := openPhaseHost(t, f.dir, phaseOptions{})
		got, err := wire.Canonical(s.Handler(principal(t, s))(t.Context(), f.finish))
		if err != nil || !bytes.Equal(got, want) || s.Close() != nil || !bytes.Equal(read("rules.jsonl"), journal) {
			t.Fatal("cache affected receipt or journal")
		}
	}
}
