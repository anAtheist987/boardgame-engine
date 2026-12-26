//go:build bge_test

package exec_test

import (
	"bytes"
	"errors"
	"slices"
	"strconv"
	"testing"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

// Only B knows the card. Its identity also binds B's private decision
// context while the public prompt and window stay open.
type samplingProvider struct {
	*fixture
	labels []string
	fault  string
}

func (p *samplingProvider) TestResample(s state, observer string, seed [32]byte) (state, []string, error) {
	if observer == "B" {
		return s, nil, nil
	}
	switch p.fault {
	case "error":
		return s, p.labels, errors.New(canary)
	case "panic":
		s.Draft["A"]++
		panic(canary)
	case "unchanged", "source drift":
		return s, p.labels, nil
	case "stuck":
		s.Phase = "stuck"
	}
	s.Secret = canary + strconv.Itoa(int(seed[31]))
	return s, p.labels, nil
}

func (p *samplingProvider) Observe(s state, seat string) (wire.View, error) {
	v, err := p.fixture.Observe(s, seat)
	if seat == "B" || p.fault == "observer" && s.Secret != canary {
		v.Zones = []wire.Zone{{ID: s.Secret, Kind: "card", Owner: &seat}}
		if p.fault == "invalid opponent" {
			v.Zones[0].ID = ""
		}
	}
	return v, err
}

func (p *samplingProvider) Decisions(s state, seat string) ([]exec.Decision, error) {
	ds, err := p.fixture.Decisions(s, seat)
	if len(ds) > 0 {
		if seat == "B" {
			ds[0].Context += s.Secret
			if p.fault == "replaced prompt" {
				ds[0].Key = "other"
			}
		} else if p.fault == "context" {
			// Even re-inspecting the original now returns this new context.
			ds[0].Context += canary
		}
	}
	return ds, err
}

func (p *samplingProvider) Status(s state, seat string) (exec.Status, error) {
	st, err := p.fixture.Status(s, seat)
	switch p.fault {
	case "guidance":
		st.WaitingOn = []string{"B"}
	case "control":
		st.Amend = true
	}
	return st, err
}

func (p *samplingProvider) Decode(b []byte) (state, error) {
	s, err := p.fixture.Decode(b)
	if p.fault == "source drift" && s.Secret == canary {
		s.Secret += "drift"
	}
	if s.Secret != canary {
		switch p.fault {
		case "decode":
			return s, errors.New(canary)
		case "lossy":
			s.Secret = canary
		}
	}
	return s, err
}

func samplingHost(t *testing.T, scenario string) (*host, *samplingProvider) {
	t.Helper()
	p := &samplingProvider{fixture: &fixture{}, labels: []string{"hand:B"}}
	pins := kernel.Versions{Game: "T", GameBuild: "1", ProviderBuild: "2", Data: "3", Index: "4",
		Ledger: "5", Storage: "storage-v1", Canon: kernel.CanonVersion, RNG: kernel.RNGVersion}
	h := &host{t: t, g: p.fixture, factory: exec.Bind[state](p, pins, "certified"),
		cfg: wire.Config{Scenario: scenario, Seats: []string{"A", "B"}}}
	h.e = h.fresh()
	r := request("new", "A")
	r.Game, r.CommandID, r.Config = "T", "test_create_0001", &h.cfg
	h.write(r)
	return h, p
}

func sampleAt(t *testing.T, e exec.Engine, seed [32]byte) exec.TestSample {
	t.Helper()
	got, err := exec.TestResample(e, "A", seed)
	if err != nil || !got.Resampled || !got.AlternativesExist || !got.WitnessedChange ||
		!slices.Equal(got.ChangedPartitions, []string{"hand:B"}) || bytes.Contains(encoded(t, got), []byte(canary)) {
		t.Fatal("missing or unsafe private change witness")
	}
	return got
}

func foldSampleEntries(t *testing.T, e exec.Engine, entries []entry) {
	t.Helper()
	for _, item := range entries {
		if e.Replay(item.r, item.o.Result, item.o.Step) != nil {
			t.Fatal("sample replay diverged")
		}
	}
}

func TestResampleAnchorAndSuffix(t *testing.T) {
	h, p := samplingHost(t, "serial")
	h.write(move("A", h.basis("A"), "draw", 1))
	h.write(move("A", h.basis("A"), "increment", 2))
	anchor := len(h.journal)
	restored := h.fresh()
	if err := restored.Restore(checkpoint(t, h.e), *h.journal[anchor-1].o.Step); err != nil {
		t.Fatal(err)
	}
	original := h.fresh()
	foldSampleEntries(t, original, h.journal)
	draw := move("A", h.basis("A"), "draw", 3)
	expand := request("expand", "A")
	expand.Basis = draw.Basis

	seed := [32]byte{31: 17}
	oldB := h.send(request("view", "B"))
	got := sampleAt(t, h.e, seed)
	got.ChangedPartitions[0] = "edited"
	if p.labels[0] != "hand:B" {
		t.Fatal("returned labels alias the provider")
	}
	newB := h.send(request("view", "B"))
	if oldB.Rev != newB.Rev || oldB.Data.(wire.ViewData).View.Zones[0].ID != canary ||
		newB.Data.(wire.ViewData).View.Zones[0].ID != canary+"17" {
		t.Fatal("B did not witness the seeded alternative at the same revision")
	}
	for _, r := range []wire.Request{
		request("view", "A"), request("log", "A"), request("log", "B"), expand, preview(draw),
	} {
		want := original.Prepare(r, nil).Result
		if !want.OK || !bytes.Equal(encoded(t, want), encoded(t, h.send(r))) {
			t.Fatalf("%s drift at sampling boundary", r.Cmd)
		}
	}
	checkCode(t, h.e.Prepare(undo("ctl.undo@3", 1, 4), nil).Result, "UNDO_FLOOR")
	if !h.e.Prepare(undo("ctl.undo@3", 2, 5), nil).Result.OK {
		t.Fatal("lost reversible suffix")
	}

	want := original.Prepare(draw, nil)
	actual := h.write(draw)
	step := h.journal[anchor].o.Step
	if !want.Result.OK || !bytes.Equal(encoded(t, want.Result), encoded(t, actual)) ||
		!bytes.Equal(want.Step.Random, step.Random) || step.StateHash == want.Step.StateHash {
		t.Fatal("expected identical next draw and receipt in distinct worlds")
	}
	h.write(move("A", h.basis("A"), "increment", 6))
	if original.Replay(draw, actual, step) == nil {
		t.Fatal("suffix accepted without the sample")
	}
	sampleAt(t, original, [32]byte{31: 18})
	if original.Replay(draw, actual, step) == nil {
		t.Fatal("suffix accepted after a different sample")
	}
	fresh := h.fresh()
	h.g.replay = true
	foldSampleEntries(t, fresh, h.journal[:anchor])
	sampleAt(t, fresh, seed)
	foldSampleEntries(t, fresh, h.journal[anchor:])
	sampleAt(t, restored, seed)
	foldSampleEntries(t, restored, h.journal[anchor:])
	if !bytes.Equal(checkpoint(t, h.e), checkpoint(t, fresh)) ||
		!bytes.Equal(checkpoint(t, h.e), checkpoint(t, restored)) {
		t.Fatal("sampled suffix did not recover the same frontier")
	}
}

func TestRestoreInspectionFailure(t *testing.T) {
	h, p := samplingHost(t, "all")
	h.write(move("A", h.basis("A"), "draft.add", 1))
	cp := checkpoint(t, h.e)
	step := *h.journal[1].o.Step
	e := h.fresh()
	// Fail after rebuilding sparse rows, when checking the latest views.
	p.fault = "invalid opponent"
	if e.Restore(cp, step) == nil || e.Check(request("view", "A")) != "NOT_YOURS" {
		t.Fatal("published before validating all views")
	}
	p.fault = ""
	if e.Restore(cp, step) != nil || !bytes.Equal(cp, checkpoint(t, e)) {
		t.Fatal("failed restore retained partial history")
	}
	seed := [32]byte{31: 42}
	sampleAt(t, e, seed)
	sampleAt(t, h.e, seed)
	if !bytes.Equal(checkpoint(t, h.e), checkpoint(t, e)) {
		t.Fatal("sparse restored sample diverged")
	}
}

func TestResamplePendingOpponent(t *testing.T) {
	h, p := samplingHost(t, "any")
	a, b := h.basis("A"), h.basis("B")
	p.fault = "replaced prompt"
	rejectSample(t, h.e, "A", "PROVIDER_FAULT")
	p.fault = ""
	sampleAt(t, h.e, [32]byte{})
	if h.basis("A") != a || h.basis("B") != b {
		t.Fatal("sample reissued a pending prompt")
	}
	h.write(move("A", a, "pass", 1))
	h.write(move("B", b, "win", 2))
}

func TestResampleNoAlternative(t *testing.T) {
	h, _ := samplingHost(t, "serial")
	before := checkpoint(t, h.e)
	got, err := exec.TestResample(h.e, "B", [32]byte{})
	if err != nil || !got.Resampled || got.AlternativesExist || got.WitnessedChange ||
		len(got.ChangedPartitions) != 0 || !bytes.Equal(before, checkpoint(t, h.e)) {
		t.Fatal("invented a change when the observer knows the only card")
	}
}

func rejectSample(t *testing.T, e exec.Engine, seat, code string) {
	t.Helper()
	got, err := exec.TestResample(e, seat, [32]byte{})
	if err == nil || err.Error() != code || got.Resampled || got.AlternativesExist ||
		got.WitnessedChange || got.ChangedPartitions != nil {
		t.Fatal("unsafe sampling failure")
	}
}

func TestResampleUnsupportedOrInvalidTarget(t *testing.T) {
	rejectSample(t, nil, "A", "UNSUPPORTED")
	rejectSample(t, create(t, "serial", "A").e, "A", "UNSUPPORTED")
	h, _ := samplingHost(t, "serial")
	rejectSample(t, h.fresh(), "A", "PROVIDER_FAULT")
	rejectSample(t, h.e, "outsider", "PROVIDER_FAULT")
}

func TestResampleRejectsWithoutPublishing(t *testing.T) {
	for _, fault := range []string{
		"error", "panic", "unchanged", "unlabelled", "duplicate", "malformed",
		"stuck", "decode", "lossy", "source drift", "observer", "context", "guidance", "control", "invalid opponent",
	} {
		t.Run(fault, func(t *testing.T) {
			h, p := samplingHost(t, "serial")
			before := checkpoint(t, h.e)
			a, b := encoded(t, h.view("A")), encoded(t, h.view("B"))
			p.fault = fault
			switch fault {
			case "unlabelled":
				p.labels = nil
			case "duplicate":
				p.labels = []string{"hand:B", "hand:B"}
			case "malformed":
				p.labels = []string{"hand:B", canary + "\n"}
			}
			rejectSample(t, h.e, "A", "PROVIDER_FAULT")
			if !bytes.Equal(before, checkpoint(t, h.e)) || !bytes.Equal(a, encoded(t, h.view("A"))) ||
				!bytes.Equal(b, encoded(t, h.view("B"))) {
				t.Fatal("rejected candidate changed the frontier")
			}
		})
	}
}
