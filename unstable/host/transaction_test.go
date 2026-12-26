package host

import (
	"errors"
	"testing"
	"time"

	"bge.invalid/engine/unstable/storage"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

// probeEngine has no game rules. Exercise the host's transaction and recovery
// boundaries against the actual storage and admission services.
type probeEngine struct {
	versions  kernel.Versions
	onPublish func() error
	onReplay  func()
	onRestore func()
	parked    chan struct{}
	ready     bool
}

func probeFactory(p *probeEngine) exec.Factory {
	digest, _ := wire.Digest("test")
	v := kernel.Versions{Game: "TEST", GameBuild: "test", ProviderBuild: "test", Data: digest, Index: digest, Ledger: digest,
		Storage: storage.StorageVersion, Canon: kernel.CanonVersion, RNG: kernel.RNGVersion}
	return exec.Factory{Versions: v, Privacy: "uncertified", Open: func(_ string, c wire.Config, _ [32]byte) (exec.Engine, error) {
		p.versions = v
		p.versions.Config, _ = wire.Digest(c)
		return p, nil
	}}
}
func (p *probeEngine) Pins() kernel.Versions       { return p.versions }
func (p *probeEngine) Check(wire.Request) string   { return "" }
func (p *probeEngine) Checkpoint() ([]byte, error) { return []byte("confirmed"), nil }
func (p *probeEngine) Restore(b []byte, at exec.Step) error {
	if string(b) != "confirmed" || at.Seq != 1 {
		return errors.New("checkpoint")
	}
	p.onRestore()
	return nil
}
func (p *probeEngine) Replay(r wire.Request, _ wire.Response, step *exec.Step) error {
	if r.Cmd != "new" || step.Seq != 1 || string(step.Facts) != "[]" {
		return errors.New("replay")
	}
	p.onReplay()
	return nil
}
func (p *probeEngine) Ready(_ string, after *int64) (bool, string) {
	if after != nil && *after > 1 {
		return false, "USAGE"
	}
	if p.parked != nil {
		select {
		case p.parked <- struct{}{}:
		default:
		}
	}
	return p.ready, ""
}
func (p *probeEngine) Prepare(r wire.Request, _ func(wire.PreviewData) string) exec.Outcome {
	v := wire.View{Entities: []wire.Entity{}, Zones: []wire.Zone{}, Tracks: []wire.Track{}, Panels: []wire.Panel{}, Prompts: []wire.Prompt{}}
	reply := positionless(wire.ViewData{View: v, Controls: []wire.Control{}, Privacy: "uncertified"})
	reply.Rev = 1
	if r.Cmd == "wait" {
		reply.Data = wire.WaitData{View: v}
	}
	if r.Cmd != "new" {
		return exec.Outcome{Result: reply}
	}
	hash, _ := wire.Digest(v)
	reply.Receipt = &wire.CommitReceipt{Rev: 1, CommandID: r.CommandID, Events: [2]int64{1, 1}, ViewHash: hash}
	event := wire.VisibleEvent{Kind: "created", Source: "engine", RuleRef: wire.Refs{"TEST:rules#1"}, Fields: wire.Fields{}}
	step := &exec.Step{Seq: 1, UndoFloor: 1, StateHash: hash, Facts: []byte("[]"), Random: []byte("[]"), Issued: []byte("[]"), Projections: []byte("{}"),
		Batches: map[string][]wire.VisibleEvent{"A": {event}}}
	return exec.Outcome{Result: reply, Durable: true, Step: step, Publish: p.onPublish}
}

func TestSyncedPublicationAndRecovery(t *testing.T) {
	for _, checkpoint := range []bool{false, true} {
		dir := t.TempDir()
		s := openServer(t, dir)
		req := newRequest()
		var published, replayed, restored int
		p := &probeEngine{
			onPublish: func() error {
				if _, found, err := s.slot("m1").log.Lookup(req); !found || err != nil {
					return errors.New("early publication")
				}
				published++
				return nil
			},
			onReplay:  func() { replayed++ },
			onRestore: func() { restored++ },
		}
		if s.Register(probeFactory(p)) != nil || s.Register(probeFactory(p)) == nil {
			t.Fatal("registration")
		}
		g := principal(t, s)
		h := s.Handler(g)
		if got := h(t.Context(), req); !got.OK || got.Replayed || published != 1 {
			t.Fatalf("create: %+v", got.Reject)
		}
		if checkpoint {
			m := s.slot("m1")
			m.mu.Lock()
			err := m.checkpoint()
			m.mu.Unlock()
			if err != nil {
				t.Fatal("checkpoint")
			}
		}
		if s.Close() != nil {
			t.Fatal("close")
		}
		reopened := openServer(t, dir)
		if err := reopened.Register(probeFactory(p)); err != nil {
			t.Fatal(err)
		}
		fresh := principal(t, reopened)
		got := reopened.Handler(fresh)(t.Context(), req)
		if !got.OK || !got.Replayed || published != 1 || restored+replayed != 1 || (restored == 1) != checkpoint {
			t.Fatalf("restart: %+v, restored %d replayed %d", got.Reject, restored, replayed)
		}
		reopened.Revoke(fresh)
		if got := reopened.Handler(fresh)(t.Context(), req); got.ExitCode() != 4 || got.Data != nil {
			t.Fatal("revoked receipt")
		}
		observer, code := reopened.Grant(table.Binding{Match: "m1", Seat: "A", Role: table.Observer}, time.Minute)
		if code != "" || reopened.Handler(observer)(t.Context(), req).ExitCode() != 4 {
			t.Fatal("reduced access")
		}
		if reopened.Close() != nil {
			t.Fatal("close")
		}
		unpinned := openServer(t, dir)
		denied := unpinned.Handler(principal(t, unpinned))(t.Context(), req)
		if denied.Reject == nil || denied.Reject.Code != "RULES_PINNED" {
			t.Fatalf("missing pins: %+v", denied.Reject)
		}
	}
}

func TestWaitReauthorizes(t *testing.T) {
	s := openServer(t, t.TempDir())
	p := &probeEngine{parked: make(chan struct{}, 1), onPublish: func() error { return nil }}
	if err := s.Register(probeFactory(p)); err != nil {
		t.Fatal(err)
	}
	g := principal(t, s)
	h := s.Handler(g)
	if res := h(t.Context(), newRequest()); !res.OK {
		t.Fatalf("setup: %+v", res.Reject)
	}
	wait := wire.Request{V: 1, Cmd: "wait", Match: "m1", Seat: "A", Timeout: 5000}
	reply := make(chan wire.Response, 1)
	go func() { reply <- h(t.Context(), wait) }()
	select {
	case <-p.parked:
	case <-time.After(time.Second):
		t.Fatal("wait never parked")
	}
	s.Revoke(g)
	select {
	case got := <-reply:
		if got.ExitCode() != 4 || got.Rev != 0 || got.Data != nil {
			t.Fatal("leaked wait")
		}
	case <-time.After(time.Second):
		t.Fatal("wait missed revocation")
	}
	h = s.Handler(principal(t, s))
	wait.Timeout = 2
	if got := h(t.Context(), wait); !got.OK || !got.Data.(wire.WaitData).TimedOut {
		t.Fatal("bounded wait")
	}
	future := int64(2)
	wait.After = &future
	if got := h(t.Context(), wait); got.ExitCode() != 5 {
		t.Fatal("future watermark")
	}
}

func TestPublicationFailureSuspends(t *testing.T) {
	s := openServer(t, t.TempDir())
	p := &probeEngine{onPublish: func() error { return errors.New("private detail") }}
	if err := s.Register(probeFactory(p)); err != nil {
		t.Fatal(err)
	}
	h := s.Handler(principal(t, s))
	for _, code := range []string{"OUTCOME_UNKNOWN", "STORE_FAULT"} {
		got := h(t.Context(), newRequest())
		if got.Reject == nil || got.Reject.Code != code || got.Receipt != nil || got.Data != nil {
			t.Fatalf("expected %s, got %+v", code, got.Reject)
		}
	}
}
