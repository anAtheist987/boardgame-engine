package exec_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

const ref = "T:rules#1"
const canary = "SECRET_CANARY"

type state struct {
	Seats         []string
	Phase, Secret string
	Amount        int64
	Draft         map[string]int64
	Window        exec.Window
}
type body struct {
	Seats        []string
	Seat, Reason string
	Amount       int64
	Next         *exec.Window
}

func fact(kind string, b body, seats ...string) exec.Fact {
	raw, err := wire.Canonical(b)
	if err != nil {
		panic(err)
	}
	return exec.Fact{Kind: kind, Ver: 1, RuleRef: wire.Refs{ref}, Audience: seats, Body: raw}
}

type fixture struct {
	replay, wrong bool
	calls, probes int
}

func (g *fixture) Setup(tx *exec.Tx[state], cfg wire.Config) error {
	if g.replay {
		panic("Setup during recovery")
	}
	return tx.Emit(fact(cfg.Scenario, body{Seats: cfg.Seats}))
}
func (g *fixture) Decisions(s state, seat string) ([]exec.Decision, error) {
	d := exec.Decision{Key: "main", Join: "ordered", Context: fmt.Sprintf("%s.%d.%d", s.Phase, s.Amount, s.Draft[seat]), Tags: []string{"forced"}, RuleRef: wire.Refs{ref}}
	switch s.Phase {
	case "end", "stuck":
		return nil, nil
	case "all", "any":
		if !slices.Contains(s.Window.Eligible(), seat) {
			return nil, nil
		}
		d.Join = s.Phase
		d.Window = &s.Window
	case "interrupt":
		if seat != "B" {
			return nil, nil
		}
		d.Key = "child"
	default:
		if seat != "A" {
			return nil, nil
		}
	}
	return []exec.Decision{d}, nil
}
func (g *fixture) Expand(s state, seat, key, basis string, path wire.Path, cursor *string) (wire.ActionNode, error) {
	if len(path) > 0 {
		return wire.ActionNode{}, exec.Reject("NOT_A_PREFIX", "kind", wire.Refs{ref})
	}
	n := int64(1)
	return wire.ActionNode{Slot: wire.Slot{Name: "kind", Kind: "enum", RuleRef: wire.Refs{ref}}, Completeness: "exact", Total: &n,
		Options: []wire.Option{{ID: "increment", Label: "Increment", Path: action("increment").Path, Leaf: true}}}, nil
}
func (g *fixture) Apply(tx *exec.Tx[state], seat, key string, a wire.Action) error {
	if g.replay {
		panic("Apply during recovery")
	}
	g.calls++
	refs := wire.Refs{ref}
	s := tx.Read()
	s.Draft[seat] = 999
	b := body{Seat: seat, Amount: 1}
	switch a.Kind {
	case "bad":
		return exec.Reject("ILLEGAL", "kind", refs)
	case "panic":
		panic(canary)
	case "fault":
		return errors.New(canary)
	case "no-op":
		return nil
	case "bad-ref", "bad-version", "bad-audience":
		f := fact("increment", b, seat)
		if a.Kind == "bad-ref" {
			f.RuleRef = nil
		}
		if a.Kind == "bad-version" {
			f.Ver = 2
		}
		if a.Kind == "bad-audience" {
			f.Audience = []string{"foreign"}
		}
		return tx.Emit(f)
	case "hidden", "hidden-reject":
		if err := tx.Boundary(wire.Stop{Reason: "hidden", RuleRef: refs}); err != nil {
			return err
		}
		g.probes++
		if a.Kind == "hidden-reject" {
			return exec.Reject("PRIVATE_FACT", "kind", refs)
		}
	case "interrupt", "resume":
		if err := tx.Boundary(wire.Stop{Reason: "other-seat", RuleRef: refs}); err != nil {
			return err
		}
	case "draw", "draw-reject", "draw-fault":
		if err := tx.Emit(fact("increment", b, seat)); err != nil {
			return err
		}
		n, err := tx.Draw(6, refs)
		if err != nil {
			return err
		}
		if a.Kind == "draw-reject" {
			return exec.Reject("FORBIDDEN", "kind", refs)
		}
		if a.Kind == "draw-fault" {
			return errors.New(canary)
		}
		b.Amount = n
	case "draft.add", "draft.remove":
		switch a.Path[1].IDs[0] {
		case "fault":
			return tx.Emit(fact("increment", b))
		case "roll":
			_, err := tx.Draw(6, refs)
			return err
		}
		return tx.Emit(fact(a.Kind, b))
	case "draft.seal", "pass", "win", "reopen":
		if a.Kind == "draft.seal" && s.Phase != "all" {
			return exec.Reject("BAD_SEAL", "kind", refs)
		}
		w, err := tx.Join(a.Kind == "pass")
		if err != nil {
			return err
		}
		b.Next = &w
		if a.Kind == "reopen" {
			return tx.Emit(fact("reopen", b))
		}
		if len(w.Eligible()) > 0 {
			return tx.Emit(fact("progress", b))
		}
		if w.Join == "all" {
			n, err := tx.Draw(6, refs)
			if err != nil {
				return err
			}
			b.Amount = n
		}
		return tx.Emit(fact("resolved", b, s.Seats...))
	case "amend":
		if key != "ctl.amend" || a.Path[2].IDs[0] != "inc" {
			return exec.Reject("BAD_PATCH", "patch", refs)
		}
		b.Reason = a.Path[1].IDs[0]
	}
	return tx.Emit(fact(a.Kind, b, s.Seats...))
}
func (g *fixture) Reduce(s state, f exec.Fact) (state, error) {
	var b body
	dec := json.NewDecoder(bytes.NewReader(f.Body))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil || f.Ver != 1 {
		return s, errors.New(canary)
	}
	switch f.Kind {
	case "serial", "all", "any", "repair":
		if s.Phase != "" {
			return s, errors.New("duplicate genesis")
		}
		s = state{Seats: b.Seats, Phase: f.Kind, Secret: canary, Draft: map[string]int64{}}
		if f.Kind == "all" || f.Kind == "any" {
			s.Window, _ = exec.Open(f.Kind, s.Seats)
		}
	case "interrupt":
		s.Phase = "interrupt"
	case "resume":
		s.Phase = "serial"
		s.Amount++
	case "draft.add":
		s.Draft[b.Seat]++
	case "draft.remove":
		s.Draft[b.Seat]--
	case "progress":
		s.Window = *b.Next
	case "reopen":
		s.Window, _ = exec.Open("any", s.Seats)
	case "resolved":
		s.Window = *b.Next
		s.Amount += b.Amount
		s.Phase = "end"
	case "finish":
		s.Phase = "end"
	case "stuck":
		s.Phase = "stuck"
	case "increment", "hidden", "draw", "bad-fields", "amend":
		s.Amount += b.Amount
	default:
		return s, errors.New(canary)
	}
	return s, nil
}
func (g *fixture) Observe(s state, seat string) (wire.View, error) {
	if s.Phase == "end" {
		return wire.View{}, nil
	}
	return wire.View{Tracks: []wire.Track{{ID: "value", Value: s.Amount, Max: 1000000}, {ID: "draft", Value: s.Draft[seat], Max: 1000}}}, nil
}
func (g *fixture) Status(s state, seat string) (exec.Status, error) {
	return exec.Status{Where: []string{"play"}, Terminal: s.Phase == "end", Amend: s.Phase == "repair" && seat == "A", Shared: fmt.Sprint(s.Amount)}, nil
}
func (g *fixture) Redact(f exec.Fact, seat string) (*wire.VisibleEvent, error) {
	var b body
	if err := json.Unmarshal(f.Body, &b); err != nil {
		return nil, err
	}
	e := &wire.VisibleEvent{Kind: f.Kind, RuleRef: f.RuleRef, Source: "engine", Fields: wire.Fields{"amount": b.Amount}}
	if g.wrong {
		e.Fields["amount"] = int64(32)
	}
	if f.Kind == "bad-fields" {
		e.Fields["hidden"] = canary
	}
	if f.Kind == "amend" {
		e.Source = "referee"
		e.Fields = wire.Fields{"summary": "Increased", "reason": b.Reason, "referee": b.Seat}
	}
	return e, nil
}
func (g *fixture) Allow(ns, kind string, fields wire.Fields) bool {
	return ns == "event" && (len(fields) == 1 && fields["amount"] != nil || kind == "amend" && len(fields) == 3)
}
func (g *fixture) Encode(s state) ([]byte, error)       { return wire.Canonical(s) }
func (g *fixture) Decode(b []byte) (s state, err error) { err = json.Unmarshal(b, &s); return }

func request(cmd, seat string) wire.Request {
	return wire.Request{V: 1, Cmd: cmd, Seat: seat, Match: "m"}
}
func action(kind string) *wire.Action {
	return &wire.Action{Kind: kind, Path: wire.Path{{Name: "kind", IDs: []string{kind}}}}
}
func move(seat, basis, kind string, n int) wire.Request {
	r := request("commit", seat)
	r.Basis = basis
	r.CommandID = fmt.Sprintf("test_command_%04d", n)
	r.Action = action(kind)
	if strings.HasPrefix(kind, "draft.") {
		r.Cmd = "draft"
		if kind != "draft.seal" {
			r.Action.Path = append(r.Action.Path, wire.Step{Name: "itemId", IDs: []string{"item"}})
		}
	}
	return r
}
func preview(r wire.Request) wire.Request { r.Cmd = "preview"; r.CommandID = ""; return r }
func undo(basis string, to int64, n int) wire.Request {
	r := move("A", basis, "undo", n)
	r.Cmd = "undo"
	r.Action = nil
	r.To = &to
	return r
}

type entry struct {
	r wire.Request
	o exec.Outcome
}
type host struct {
	t       *testing.T
	g       *fixture
	e       exec.Engine
	factory exec.Factory
	cfg     wire.Config
	journal []entry
}

func create(t *testing.T, scenario string, seats ...string) *host {
	t.Helper()
	g := &fixture{}
	versions := kernel.Versions{Game: "T", GameBuild: "1", ProviderBuild: "2", Data: "3", Index: "4", Ledger: "5", Storage: "storage-v1", Canon: "canon-v1", RNG: "rng-v1"}
	factory := exec.Bind[state](g, versions, "certified")
	config := wire.Config{Scenario: scenario, Seats: seats}
	h := &host{t: t, g: g, factory: factory, cfg: config}
	h.e = h.fresh()
	r := request("new", "A")
	r.Game, r.CommandID, r.Config = "T", "test_create_0001", &config
	result := h.send(r)
	if !result.OK || result.Receipt.Rev != 1 || result.Receipt.Events != [2]int64{1, 1} {
		t.Fatalf("creation: %#v", result.Reject)
	}
	return h
}
func (h *host) fresh() exec.Engine {
	e, err := h.factory.Open("m", h.cfg, [32]byte{})
	if err != nil {
		h.t.Fatal(err)
	}
	return e
}

// A minimal H/S double for authorized retries and sync-before-publication.
func (h *host) send(r wire.Request) wire.Response {
	h.t.Helper()
	if r.IsWrite() {
		for _, p := range h.journal {
			if p.r.CommandID == r.CommandID && p.r.Seat == r.Seat {
				if !bytes.Equal(encoded(h.t, p.r), encoded(h.t, r)) {
					return wire.Failure("ID_REUSE")
				}
				out := p.o.Result
				out.Replayed = true
				return out
			}
		}
	}
	o := h.e.Prepare(r, nil)
	if o.Durable {
		h.journal = append(h.journal, entry{r, o})
		if o.Publish != nil {
			if err := o.Publish(); err != nil {
				h.t.Fatal(err)
			}
		}
	} else if o.Step != nil || o.Publish != nil {
		h.t.Fatal("ephemeral mutation")
	}
	return o.Result
}
func (h *host) view(seat string) wire.ViewData {
	h.t.Helper()
	r := h.send(request("view", seat))
	if !r.OK {
		h.t.Fatalf("view: %#v", r.Reject)
	}
	return r.Data.(wire.ViewData)
}
func (h *host) basis(seat string) string {
	h.t.Helper()
	p := h.view(seat).View.Prompts[0]
	return fmt.Sprintf("%s@%d", p.ID, p.Ver)
}
func encoded(t *testing.T, x any) []byte {
	t.Helper()
	b, err := wire.Canonical(x)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func checkCode(t *testing.T, r wire.Response, code string) {
	t.Helper()
	if r.OK || r.Reject == nil || r.Reject.Code != code || strings.Contains(string(encoded(t, r)), canary) {
		t.Fatalf("expected %q, got %#v", code, r.Reject)
	}
}
func (h *host) verifyReplay() {
	h.t.Helper()
	e := h.fresh()
	h.g.replay = true
	defer func() { h.g.replay = false }()
	for i, p := range h.journal {
		if err := e.Replay(p.r, p.o.Result, p.o.Step); err != nil {
			h.t.Fatalf("replay %d: %v", i, err)
		}
	}
	if !bytes.Equal(checkpoint(h.t, e), checkpoint(h.t, h.e)) {
		h.t.Fatal("fold diverged")
	}
}
func checkpoint(t *testing.T, e exec.Engine) []byte {
	t.Helper()
	b, err := e.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	return b
}
