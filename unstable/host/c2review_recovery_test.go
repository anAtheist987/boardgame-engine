//go:build bge_test && c2review

package host

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

// Snapshot the files a fresh process can see at each boundary. Never close
// the source host before capturing a cut, or use the old in-memory index.
type c2Cuts struct {
	exec.Engine
	save func(string)
}

func (e c2Cuts) Check(q wire.Request) string {
	if q.Cmd == "commit" {
		e.save("saved")
	}
	return e.Engine.Check(q)
}
func (e c2Cuts) Prepare(q wire.Request, guard func(wire.PreviewData) string) exec.Outcome {
	out := e.Engine.Prepare(q, guard)
	if q.Cmd == "commit" && out.Durable && out.Publish != nil {
		e.save("prepared")
		publish := out.Publish
		out.Publish = func() error {
			e.save("synced")
			if err := publish(); err != nil {
				return err
			}
			e.save("published")
			return nil
		}
	}
	return out
}

func c2Copy(t *testing.T, dir string) string {
	t.Helper()
	dst := t.TempDir()
	if err := os.CopyFS(dst, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	return dst
}
func c2Path(t *testing.T, dir, pattern string) string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "match-*", pattern))
	if err != nil || len(paths) != 1 {
		t.Fatal("missing or ambiguous", pattern)
	}
	return paths[0]
}

func TestC2Cuts(t *testing.T) {
	f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
	s := f.server
	s.SetCopilotWrites(true)
	p, g, d := bindApproval(t, f)
	a := Approve(p, g, d, f.finish)
	images := map[string]string{}
	save := func(name string) { images[name] = c2Copy(t, f.dir) }
	m := s.slot("m1")
	m.engine = c2Cuts{m.engine, save}
	a.seal.now = func() time.Time {
		if images["before"] == "" {
			save("before")
		}
		return time.Now()
	}
	r, why := s.Submit(t.Context(), p, a, d.Proposal, f.finish)
	if why != "" {
		t.Fatal(why)
	}
	phaseWritten(t, f.finish, r)
	if len(images) != 5 {
		t.Fatal("missed a cut")
	}
	// Model a full unsynced line that survived and one truncated at LF.
	// The production crash arm writes only half a line.
	full, err := os.ReadFile(c2Path(t, images["synced"], "rules.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	prior, err := os.ReadFile(c2Path(t, images["prepared"], "rules.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(full, prior) || len(full) <= len(prior) || full[len(full)-1] != '\n' {
		t.Fatal("no complete append")
	}
	for name, n := range map[string]int{"full": len(full), "noLF": len(full) - 1} {
		dir := c2Copy(t, images["prepared"])
		images[name] = dir
		if err := os.WriteFile(c2Path(t, dir, "rules.jsonl"), full[:n], 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Model a lost first directory entry independently of a missing file.
	// The latter must be distinguishable from a first install.
	for _, name := range []string{"lost-parent", "lost-file"} {
		dir := c2Copy(t, images["synced"])
		images[name] = dir
		pattern := "confirmation-*"
		if name == "lost-file" {
			pattern += "/table/snapshot"
		}
		if err := os.Rename(c2Path(t, dir, pattern), filepath.Join(dir, "withheld")); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct {
		name, want string
		rev        int64
	}{
		{"before", "NO_PENDING", 1}, {"saved", "NOT_DONE", 1}, {"prepared", "NOT_DONE", 1},
		{"noLF", "NOT_DONE", 1}, {"full", "DONE", 2}, {"synced", "DONE", 2}, {"published", "DONE", 2},
		{"lost-parent", "NO_PENDING", 2}, {"lost-file", "OUTCOME_UNKNOWN", 2},
	} {
		t.Run(row.name, func(t *testing.T) {
			want := row.want
			for range 2 {
				restarted := openPhaseHost(t, images[row.name], phaseOptions{})
				if restarted.CopilotWrites() {
					t.Fatal("enabled on restart")
				}
				owner := principal(t, restarted)
				if id, receipt, code := restarted.ReconcileConfirmation(p, ""); id != "" || receipt != nil || code != "NOT_YOURS" {
					t.Fatal("old capability survived")
				}
				id, receipt, code := restarted.ReconcileConfirmation(owner, "")
				if code != want || (receipt != nil) != (want == "DONE") {
					t.Fatalf("got %s want %s", code, want)
				}
				if want == "DONE" || want == "NOT_DONE" {
					if id != f.finish.CommandID {
						t.Fatal("wrong identity")
					}
					if _, _, ack := restarted.ReconcileConfirmation(owner, id); ack != want {
						t.Fatal("wrong acknowledgement")
					}
					want = "NO_PENDING"
				} else if id != "" {
					t.Fatal("identity leaked")
				}
				v := phaseOK(t, restarted.Handler(owner), wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"})
				if v.Rev != row.rev {
					t.Fatal("private recovery changed game replay")
				}
				if err := restarted.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestC2Pending(t *testing.T) {
	f := newPhaseFixture(t, phasePolicy(), phaseOptions{})
	s := f.server
	s.SetCopilotWrites(true)
	p, g, d := bindApproval(t, f)
	m := s.slot("m1")
	q := f.finish
	q.CommandID = "private_pending_01"
	m.mu.Lock()
	_, code := m.stageConfirmation(q)
	m.mu.Unlock()
	if code != "" {
		t.Fatal(code)
	}
	r, reason := s.Submit(t.Context(), p, Approve(p, g, d, f.finish), d.Proposal, f.finish)
	if r.OK || reason != "OUTCOME_UNKNOWN" {
		t.Fatal("pending replaced")
	}
	if id, _, code := s.ReconcileConfirmation(p, ""); code != "NOT_DONE" || id != q.CommandID {
		t.Fatal("pending lost")
	}
	// Ordinary principal play remains available. A collision is not Not done.
	collision := q
	collision.Basis = "p1@2"
	m.mu.Lock()
	store, _, err := m.confirmationSlot("A")
	raw, encodeErr := wire.Canonical(collision)
	if err == nil && encodeErr == nil {
		err = store.SaveSync(raw)
	}
	m.mu.Unlock()
	if err != nil || encodeErr != nil {
		t.Fatal("collision setup")
	}
	phaseWritten(t, q, phaseOK(t, f.owner, q))
	if id, receipt, code := s.ReconcileConfirmation(p, q.CommandID); id != "" || receipt != nil || code != "OUTCOME_UNKNOWN" {
		t.Fatal("ID collision misclassified")
	}
}
