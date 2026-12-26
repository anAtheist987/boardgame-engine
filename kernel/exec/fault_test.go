package exec_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

const panicMarker = "private_callback_canary"

type faultProbe struct {
	*fixture
	method string
}

func (p *faultProbe) Setup(tx *exec.Tx[state], cfg wire.Config) error {
	if p.method == "Setup" {
		panic(panicMarker)
	}
	return p.fixture.Setup(tx, cfg)
}
func (p *faultProbe) Apply(tx *exec.Tx[state], seat, key string, a wire.Action) error {
	switch p.method {
	case "Apply":
		return errors.New(panicMarker)
	case "late":
		if err := tx.Boundary(wire.Stop{Reason: "hidden", RuleRef: wire.Refs{ref}}); err != nil {
			return err
		}
		return errors.New(panicMarker)
	}
	return p.fixture.Apply(tx, seat, key, a)
}
func (p *faultProbe) Expand(state, string, string, string, wire.Path, *string) (wire.ActionNode, error) {
	return wire.ActionNode{}, errors.New(panicMarker)
}
func (p *faultProbe) Reduce(s state, f exec.Fact) (state, error) {
	if p.method == "Reduce" {
		return state{}, errors.New(panicMarker)
	}
	return p.fixture.Reduce(s, f)
}
func (p *faultProbe) Redact(f exec.Fact, s string) (*wire.VisibleEvent, error) {
	if p.method == "Redact" && s == "B" {
		panic(panicMarker)
	}
	return p.fixture.Redact(f, s)
}
func (p *faultProbe) Allow(ns, k string, fields wire.Fields) bool {
	if p.method == "Allow" {
		panic(panicMarker)
	}
	return p.fixture.Allow(ns, k, fields)
}
func (p *faultProbe) Status(s state, seat string) (exec.Status, error) {
	if p.method == "Status" && seat == "B" {
		return exec.Status{}, errors.New(panicMarker)
	}
	return p.fixture.Status(s, seat)
}
func (p *faultProbe) Observe(s state, seat string) (wire.View, error) {
	if p.method == "Observe" && seat == "B" {
		panic(panicMarker)
	}
	return p.fixture.Observe(s, seat)
}
func (p *faultProbe) Decisions(s state, seat string) ([]exec.Decision, error) {
	if p.method == "Decisions" && seat == "B" {
		panic(panicMarker)
	}
	return p.fixture.Decisions(s, seat)
}
func (p *faultProbe) Encode(s state) ([]byte, error) {
	if p.method == "Encode" {
		return nil, errors.New(panicMarker)
	}
	return p.fixture.Encode(s)
}
func (p *faultProbe) Decode(b []byte) (state, error) {
	if p.method == "Decode" {
		panic(panicMarker)
	}
	return p.fixture.Decode(b)
}

func TestPrivateFault(t *testing.T) {
	h := create(t, "serial", "A", "B")
	p := &faultProbe{fixture: h.g}
	h.factory = exec.Bind[state](p, h.factory.Versions, "certified")
	start := h.journal[0]
	for _, method := range []string{"Setup", "Expand", "Apply", "late", "Reduce", "Redact", "Allow", "Status", "Observe", "Decisions", "Encode", "Decode", "no-op"} {
		t.Run(method, func(t *testing.T) {
			p.method = ""
			e := h.fresh()
			r := move("A", "p1@1", "increment", 1)
			want := exec.Fault{Method: method, Key: "main", Seat: "A", Detail: panicMarker}
			var before []byte
			if method != "Setup" {
				if err := e.Replay(start.r, start.o.Result, start.o.Step); err != nil {
					t.Fatal(err)
				}
				before = checkpoint(t, e)
			}
			switch method {
			case "Setup":
				r, want.Key = start.r, ""
			case "Expand":
				r = wire.Request{V: 1, Match: "m", Seat: "A", Cmd: "expand", Basis: "p1@1"}
			case "late":
				want.Method = "Apply"
			case "Status", "Observe", "Decisions", "Redact":
				want.Seat = "B"
			case "no-op":
				r = move("A", "p1@1", "no-op", 1)
				want.Method, want.Detail = "Apply", "provider returned success without emitting facts"
			}
			p.method = method
			out := e.Prepare(r, nil)
			if out.Durable || out.Step != nil || out.Publish != nil || !bytes.Equal(raw(t, out.Result), raw(t, wire.Failure("PROVIDER_FAULT"))) {
				t.Fatal("public fault changed")
			}
			f, ok := exec.LastFault(e)
			if !ok || f != want {
				t.Fatalf("got %+v, want %+v", f, want)
			}
			f.Detail = "altered"
			if again, _ := exec.LastFault(e); again != want {
				t.Fatal("returned alias")
			}
			if _, ok := exec.LastFault(h.e); ok {
				t.Fatal("cross-match fault")
			}
			if before != nil {
				if !bytes.Equal(before, checkpoint(t, e)) {
					t.Fatal("fault changed checkpoint")
				}
				for _, seat := range h.cfg.Seats {
					v := e.Prepare(request("view", seat), nil).Result
					if !v.OK || strings.Contains(string(raw(t, v)), panicMarker) {
						t.Fatal("diagnostic reached seat")
					}
				}
			}
		})
	}
}
