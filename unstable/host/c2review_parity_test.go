//go:build bge_test && c2review

package host

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/table"
)

// This file also builds alone on the pre-advice split. Include the table and
// forced checkpoint, which the paired CLI and seeded journal gates omit.
func TestC2OffBytes(t *testing.T) {
	now := time.Unix(100, 0)
	s := openPhaseHost(t, t.TempDir(), phaseOptions{now: func() time.Time { return now }})
	s.TestSetup(&[32]byte{42}, "")
	p := principal(t, s)
	h := s.Handler(p)
	log := sha256.New()
	call := func(q wire.Request, retry bool) {
		r := h(t.Context(), q)
		if !r.OK || r.Replayed != retry {
			t.Fatalf("unexpected %s %s reply %v", q.Cmd, q.Op, r.Reject)
		}
		b, err := wire.Canonical(r)
		if err != nil {
			t.Fatal(err)
		}
		log.Write(append(b, '\n'))
	}
	create := newRequest()
	create.Game = "DEMO"
	call(create, false)
	cfg := phaseTable("configure", "review_config_001")
	pol := phasePolicy()
	cfg.Policy = &pol
	call(cfg, false)
	player, code := s.Grant(table.Binding{Seat: "A", Match: "m1", Role: table.Delegate}, time.Minute)
	if code != "" {
		t.Fatal(code)
	}
	status := phaseTable("status", "")
	call(status, false)
	if code := s.Channels("m1", []wire.Channel{{ID: "room", Kind: "public", Window: "w1", Members: []string{"A"}}}); code != "" {
		t.Fatal(code)
	}
	send := phaseTable("send", "review_message_001")
	send.Channel, send.Window, send.Text = "room", "w1", "one message"
	call(send, false)
	call(send, true)
	key := phaseTable("activity", "review_activity_001")
	key.Input = "key"
	call(key, false)
	now = now.Add(time.Second)
	call(key, true)
	call(status, false)
	select {
	case <-player.Done():
	default:
		t.Fatal("playing grant survived")
	}
	v := wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"}
	call(v, false)
	q := wire.Request{V: 1, Cmd: "commit", Match: "m1", Seat: "A", Basis: "p1@1", CommandID: "review_finish_001", Action: &wire.Action{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}}}
	call(q, false)
	call(q, true)
	call(v, false)
	if err := s.TestCheckpoint("m1"); err != nil {
		t.Fatal(err)
	}
	dir := s.slot("m1").dir
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if slots, err := filepath.Glob(filepath.Join(dir, "confirmation-*")); err != nil || len(slots) != 0 {
		t.Fatal("unexpected advice state")
	}
	// Captured by this recipe before testing the pins.
	if got := hex.EncodeToString(log.Sum(nil)); got != "79498a52db8cca1279deb7a18bbe555b1a4f2789f3c52a534bd40a8ad61a5037" {
		t.Errorf("changed replies %s", got)
	}
	for _, file := range []struct{ name, sum string }{
		{"rules.jsonl", "a583c79ce91928144bedfb04e5af70d737a7e22a8b7eac75a76aebdc2cbf6b74"},
		{"rules.idx", "99a8097d4136830acaeb4d10ecc352e6ac58ae1b67be917aa740ee979d1a06cb"},
		{"checkpoint.json", "ad7dff452d9e1e13f56ecaf087c69bc2332bcc41f0189b8c14929c715e1df9f8"},
		{"table/snapshot", "561c5700296a418df6234da061ad3ee00a958583f3fdc46d61e3a9b13ea181a7"},
	} {
		b, err := os.ReadFile(filepath.Join(dir, file.name))
		if err != nil || len(b) == 0 {
			t.Fatal(file.name, err)
		}
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != file.sum {
			t.Errorf("changed %s %x", file.name, sum)
		}
	}
}
