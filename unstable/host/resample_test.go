//go:build bge_test

package host

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

// This two-seat fixture exercises the real tagged K and S boundaries. It is
// injected only in host component tests and supplies no title evidence.
type sampleState struct {
	Turn, Hidden, Fog, Roll int64
}

type sampleProvider struct {
	mode  string
	calls int
	turn  int64
}

func sampleFact(tx *exec.Tx[sampleState], kind string, roll int64) error {
	body, err := wire.Canonical(struct{ Roll int64 }{roll})
	if err != nil {
		return err
	}
	return tx.Emit(exec.Fact{Kind: kind, Ver: 1, RuleRef: wire.Refs{"TEST:rules#1"}, Audience: []string{"A", "B"}, Body: body})
}

func (*sampleProvider) Setup(tx *exec.Tx[sampleState], _ wire.Config) error {
	return sampleFact(tx, "deal", 0)
}

func (*sampleProvider) Decisions(s sampleState, seat string) ([]exec.Decision, error) {
	if seat != "A" || s.Turn >= 3 {
		return nil, nil
	}
	return []exec.Decision{{Key: "answer", Context: strconv.FormatInt(s.Turn, 10), Join: "ordered", Tags: []string{"forced"}, RuleRef: wire.Refs{"TEST:rules#1"}}}, nil
}

func (*sampleProvider) Expand(sampleState, string, string, string, wire.Path, *string) (wire.ActionNode, error) {
	return wire.ActionNode{}, errors.New("no expansion")
}

func (*sampleProvider) Apply(tx *exec.Tx[sampleState], _, _ string, a wire.Action) error {
	var roll int64
	if a.Kind == "roll" {
		n, err := tx.Draw(1000, wire.Refs{"TEST:rules#1"})
		if err != nil {
			return err
		}
		roll = n
	}
	return sampleFact(tx, a.Kind, roll)
}

func (*sampleProvider) Reduce(s sampleState, f exec.Fact) (sampleState, error) {
	var body struct{ Roll int64 }
	if err := json.Unmarshal(f.Body, &body); err != nil {
		return s, err
	}
	s.Turn++
	s.Roll = body.Roll
	return s, nil
}

func (*sampleProvider) Observe(s sampleState, seat string) (wire.View, error) {
	tracks := []wire.Track{{ID: "turn", Value: s.Turn, Min: 0, Max: 3}, {ID: "roll", Value: s.Roll, Min: 0, Max: 1000}}
	if seat == "B" {
		tracks = append(tracks, wire.Track{ID: "private", Value: s.Hidden, Min: 0, Max: 256})
	}
	return wire.View{Entities: []wire.Entity{}, Zones: []wire.Zone{}, Tracks: tracks, Panels: []wire.Panel{}, Prompts: []wire.Prompt{}}, nil
}

func (*sampleProvider) Status(s sampleState, _ string) (exec.Status, error) {
	if s.Turn >= 3 {
		return exec.Status{Where: []string{"terminal"}, Terminal: true}, nil
	}
	return exec.Status{Where: []string{"response"}}, nil
}

func (*sampleProvider) Redact(f exec.Fact, _ string) (*wire.VisibleEvent, error) {
	return &wire.VisibleEvent{Kind: f.Kind, Source: "engine", RuleRef: f.RuleRef, Fields: wire.Fields{}}, nil
}
func (*sampleProvider) Allow(ns, _ string, fields wire.Fields) bool {
	return ns == "event" && len(fields) == 0
}
func (*sampleProvider) Encode(s sampleState) ([]byte, error) { return wire.Canonical(s) }
func (*sampleProvider) Decode(raw []byte) (s sampleState, err error) {
	err = json.Unmarshal(raw, &s)
	return
}

func (p *sampleProvider) TestResample(s sampleState, observer string, seed [32]byte) (sampleState, []string, error) {
	p.calls++
	p.turn = s.Turn
	if observer != "A" || s.Hidden != 0 {
		return s, nil, errors.New("unavailable")
	}
	switch p.mode {
	case "fault":
		return s, nil, errors.New("private detail")
	case "panic":
		panic("private detail")
	case "unique":
		return s, nil, nil
	case "claim":
		return s, []string{"hand:B"}, nil
	case "unseen":
		s.Fog++
	case "leak":
		s.Roll++
		s.Hidden++
	case "no-label":
		s.Hidden++
		return s, nil, nil
	case "duplicate":
		s.Hidden++
		return s, []string{"hand:B", "hand:B"}, nil
	case "drift":
		s.Hidden = 200
	default:
		s.Hidden = 1 + int64(seed[0])
	}
	return s, []string{"hand:B"}, nil
}

func sampleServer(t *testing.T, dir string, p *sampleProvider) *Server {
	t.Helper()
	s := openServer(t, dir)
	var provider exec.Provider[sampleState] = p
	if p.mode == "unsupported" {
		provider = struct{ exec.Provider[sampleState] }{p}
	}
	f := exec.Bind[sampleState](provider, probeFactory(&probeEngine{}).Versions, "uncertified")
	if err := s.Register(f); err != nil {
		t.Fatal(err)
	}
	seed := [32]byte{9}
	s.TestSetup(&seed, "")
	return s
}

func sampleSetup(t *testing.T, p *sampleProvider, checkpoint bool) string {
	t.Helper()
	dir := t.TempDir()
	s := sampleServer(t, dir, p)
	r := newRequest()
	r.Config.Seats = []string{"A", "B"}
	reply := s.Handler(principal(t, s))(t.Context(), r)
	if !reply.OK {
		t.Fatal("fixture creation:", reply.Reject.Code)
	}
	if checkpoint && s.TestCheckpoint("m1") != nil {
		t.Fatal("baseline checkpoint")
	}
	if s.Close() != nil {
		t.Fatal("baseline close")
	}
	return dir
}

func sampleDigest(t *testing.T, s *Server) DigestData {
	t.Helper()
	data, err := s.TestDigest("m1")
	if err != nil {
		t.Fatal("digest:", err)
	}
	return data
}

func sampleCommit(t *testing.T, s *Server, kind string) wire.Response {
	t.Helper()
	h := s.Handler(principal(t, s))
	view := h(t.Context(), wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"})
	if !view.OK {
		t.Fatal("view:", view.Reject.Code)
	}
	prompt := view.Data.(wire.ViewData).View.Prompts[0]
	action := &wire.Action{Kind: kind, Path: wire.Path{{Name: "kind", IDs: []string{kind}}}}
	r := wire.Request{V: 1, Cmd: "commit", Match: "m1", Seat: "A", CommandID: "sample_request_" + kind,
		Action: action, Basis: prompt.ID + "@" + strconv.FormatInt(prompt.Ver, 10)}
	reply := h(t.Context(), r)
	if !reply.OK {
		t.Fatal("commit:", reply.Reject.Code)
	}
	return reply
}

func TestCloneRestartAndSuffix(t *testing.T) {
	p := &sampleProvider{}
	dir := sampleSetup(t, p, true)
	original := sampleServer(t, sampleSetup(t, p, false), p)
	before := sampleDigest(t, original)
	s := sampleServer(t, dir, p)
	seed := [32]byte{3}
	got, err := s.TestResample("m1", "A", seed)
	if err != nil || !got.Resampled || !got.AlternativesExist || !got.WitnessedChange || len(got.ChangedPartitions) != 1 {
		t.Fatalf("sample failed, calls=%d, error=%v", p.calls, err)
	}
	sampled := sampleDigest(t, s)
	if sampled.Seq != before.Seq || sampled.StateHash == before.StateHash || sampled.ViewHashes["A"] != before.ViewHashes["A"] ||
		sampled.ViewHashes["B"] == before.ViewHashes["B"] || !reflect.DeepEqual(sampled.OpenPrompts, before.OpenPrompts) ||
		sampled.RNGCounter != before.RNGCounter {
		t.Fatal("sample did not preserve the observer and change the opponent")
	}
	if s.TestCheckpoint("m1") == nil || s.slot("m1").hooks.due(32) {
		t.Fatal("sampled checkpoint enabled")
	}
	if _, err := s.TestResample("m1", "A", seed); err == nil || p.calls != 1 {
		t.Fatal("stacked sample")
	}
	s.Close()
	s = sampleServer(t, dir, p)
	if !reflect.DeepEqual(sampleDigest(t, s), sampled) || p.calls != 2 {
		t.Fatal("anchor changed on reopen")
	}
	if _, err := s.TestResample("m1", "A", seed); err == nil || p.calls != 2 {
		t.Fatal("reopened sample stacked")
	}
	if !reflect.DeepEqual(sampleCommit(t, s, "answer"), sampleCommit(t, original, "answer")) {
		t.Fatal("observer write changed")
	}
	advanced := sampleDigest(t, s)
	s.Close()
	s = sampleServer(t, dir, p)
	if !reflect.DeepEqual(sampleDigest(t, s), advanced) || p.calls != 3 || advanced.Seq != 2 {
		t.Fatal("suffix replay diverged")
	}
	if !reflect.DeepEqual(sampleCommit(t, s, "roll"), sampleCommit(t, original, "roll")) {
		t.Fatal("future draw changed")
	}
	final := sampleDigest(t, s)
	if final.RNGCounter == 0 || final.RNGCounter != sampleDigest(t, original).RNGCounter {
		t.Fatal("RNG position changed")
	}
	s.Close()
	s = sampleServer(t, dir, p)
	if !reflect.DeepEqual(sampleDigest(t, s), final) || p.calls != 4 {
		t.Fatal("draw replay diverged")
	}
}

func TestCloneLaterAnchor(t *testing.T) {
	p := &sampleProvider{}
	dir := sampleSetup(t, p, true)
	s := sampleServer(t, dir, p)
	sampleCommit(t, s, "answer")
	before := sampleDigest(t, s)
	s.Close()

	s = sampleServer(t, dir, p)
	result, err := s.TestResample("m1", "A", [32]byte{7})
	if err != nil || !result.WitnessedChange || !reflect.DeepEqual(result.ChangedPartitions, []string{"opponent:view"}) || p.turn != 2 {
		t.Fatal("sample not bound to later head")
	}
	now := sampleDigest(t, s)
	if now.Seq != 2 || now.StateHash == before.StateHash || !reflect.DeepEqual(now.OpenPrompts, before.OpenPrompts) {
		t.Fatal("wrong sampled frontier")
	}
	sampleCommit(t, s, "roll")
	final := sampleDigest(t, s)
	s.Close()
	s = sampleServer(t, dir, p)
	if !reflect.DeepEqual(final, sampleDigest(t, s)) || p.turn != 2 || p.calls != 2 {
		t.Fatal("expected sampling at second record before replaying third")
	}
}

func TestCloneRejectsFalseEvidence(t *testing.T) {
	for _, mode := range []string{"unsupported", "fault", "panic", "unique", "claim", "unseen", "leak", "no-label", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			p := &sampleProvider{mode: mode}
			s := sampleServer(t, sampleSetup(t, p, false), p)
			before := sampleDigest(t, s)
			result, err := s.TestResample("m1", "A", [32]byte{})
			if mode == "unique" {
				if err != nil || !result.Resampled || result.AlternativesExist {
					t.Fatal("unique world")
				}
			} else if err == nil || (err != ErrStore && err != errUnsupportedSample) {
				t.Fatal("unsafe result")
			}
			if mode == "unsupported" && err != errUnsupportedSample {
				t.Fatal("missing sampler must stay unsupported")
			}
			if result.WitnessedChange || (mode != "unique" && result.Resampled) || len(result.ChangedPartitions) > 0 {
				t.Fatal("false evidence")
			}
			if !reflect.DeepEqual(sampleDigest(t, s), before) {
				t.Fatal("failure changed state")
			}
			if _, err := os.Lstat(filepath.Join(s.slot("m1").dir, anchorDir)); !os.IsNotExist(err) {
				t.Fatal("failure left marker")
			}
		})
	}
}
