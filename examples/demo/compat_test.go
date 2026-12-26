package demo

import (
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

// The original white-box tests use the private string position and a
// zero-value provider. Keep those spellings here only. All assertions run
// against the shipped declaration, including path and envelope checks.
type position string

const (
	play     position = "play"
	terminal position = "terminal"
)

func (p position) state() state {
	if p == "" {
		return state{}
	}
	return state{1, string(p)}
}

type provider struct{}

func declared() game.Provider[state] {
	p, err := rules()
	if err != nil {
		panic(err)
	}
	return p
}

func (provider) Reduce(p position, f game.Fact) (position, error) {
	s, err := declared().Reduce(p.state(), f)
	return position(s.Position), err
}
func (provider) Status(p position, seat string) (game.Status, error) {
	return declared().Status(p.state(), seat)
}
func (provider) Redact(f game.Fact, seat string) (*wire.VisibleEvent, error) {
	return declared().Redact(f, seat)
}
func (provider) Allow(ns, kind string, f wire.Fields) bool { return declared().Allow(ns, kind, f) }
func (provider) Encode(p position) ([]byte, error)         { return declared().Encode(p.state()) }
func (provider) Decode(b []byte) (position, error) {
	s, err := declared().Decode(b)
	return position(s.Position), err
}
func (provider) Decisions(p position, seat string) ([]game.Decision, error) {
	return declared().Decisions(p.state(), seat)
}
func (provider) Observe(p position, seat string) (wire.View, error) {
	return declared().Observe(p.state(), seat)
}
func (provider) Expand(p position, seat, key, basis string, path wire.Path, cursor *string) (wire.ActionNode, error) {
	return declared().Expand(p.state(), seat, key, basis, path, cursor)
}
func fact(kind string) (game.Fact, error) { return event(kind).Fact(state{}, struct{}{}) }
func start(c wire.Config) (game.Fact, error) {
	if err := validateConfig(c); err != nil {
		return game.Fact{}, err
	}
	return fact("genesis")
}
func (p position) apply(seat, key string, a wire.Action) (game.Fact, error) {
	if err := grammar().Validate(p.state(), seat, key, a); err != nil {
		return game.Fact{}, err
	}
	return fact("ended")
}

type observer struct {
	game.Provider[state]
	calls int
}

func (p *observer) Status(s state, seat string) (game.Status, error) {
	p.calls++
	return p.Provider.Status(s, seat)
}

func TestForeignSeatRejectedBeforeStatus(t *testing.T) {
	request, _ := publicVectors(t)
	r := request("new")
	p := &observer{Provider: declared()}
	f := Factory()
	e, err := game.Bind[state](p, f.Versions, f.Privacy).Open(r.Match, *r.Config, [32]byte{})
	if err != nil {
		t.Fatal(err)
	}
	for _, writeCmd := range []string{"new", "commit"} {
		before := p.calls
		out := e.Prepare(request(writeCmd), nil)
		if !out.Result.OK || out.Result.Receipt == nil || !out.Durable || out.Step == nil || out.Publish == nil {
			t.Fatalf("%s failed: %+v", writeCmd, out.Result.Reject)
		}
		if out.Publish() != nil || p.calls == before {
			t.Fatal("missing authorized status")
		}
		before = p.calls
		for _, cmd := range []string{"view", "expand", "preview", "commit", "log"} {
			foreign := request(cmd)
			foreign.Seat = "B"
			denied := e.Prepare(foreign, nil)
			if denied.Result.Reject == nil || denied.Result.Reject.Code != "NOT_YOURS" || denied.Publish != nil || p.calls != before {
				t.Fatal("off-roster seat reached projection", cmd, denied.Result.Reject)
			}
		}
	}
}

func TestRestoreContinuation(t *testing.T) {
	first, e := fact("genesis")
	last, f := fact("ended")
	if e != nil || f != nil {
		t.Fatal(e, f)
	}
	if err := game.CheckCodec(declared(), []string{"A"}, []game.Fact{first}, []game.Fact{last}); err != nil {
		t.Fatal(err)
	}
}
