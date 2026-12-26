//go:build bge_test

package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/provider/examples"
	"bge.invalid/engine/provider/serve"
	"bge.invalid/engine/wire"
)

// The standard child codec is strict about message shape. The extra seat
// privately sees a card while A retains the same public decision.
type cards struct{ examples.Demo }

func (g cards) Setup(tx *exec.Tx[string], c wire.Config) error {
	c.Seats = []string{"A"}
	return g.Demo.Setup(tx, c)
}
func (g cards) Status(string, string) (exec.Status, error) {
	return g.Demo.Status("play", "A")
}
func (g cards) Decisions(_ string, seat string) ([]exec.Decision, error) {
	return g.Demo.Decisions("play", seat)
}
func (cards) Observe(card, seat string) (wire.View, error) {
	if seat == "B" {
		return wire.View{Zones: []wire.Zone{{ID: card, Kind: "card", Owner: &seat}}}, nil
	}
	return wire.View{}, nil
}
func (cards) Encode(card string) ([]byte, error) { return wire.Canonical(card) }
func (cards) Decode(b []byte) (string, error) {
	var card string
	err := json.Unmarshal(b, &card)
	return card, err
}

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "probe-child" {
		f := demo.Factory()
		info := serve.Info{Version: 1, Versions: f.Versions, Privacy: f.Privacy}
		if serve.Serve[string](cards{}, info, os.Stdin, os.Stdout) != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func probeSpec() Spec {
	f := demo.Factory()
	return Spec{Command: os.Args[0], Args: []string{"probe-child"}, Versions: f.Versions, Privacy: f.Privacy}
}

func createRequest() wire.Request {
	return wire.Request{V: 1, Cmd: "new", Match: "m1", Seat: "A", Game: "DEMO", CommandID: "probe_create_0001",
		Config: &wire.Config{Scenario: "single", Seats: []string{"A", "B"}, Variants: wire.Fields{}}}
}

func probeEngine(t *testing.T, f exec.Factory) exec.Engine {
	t.Helper()
	r := createRequest()
	e, err := f.Open(r.Match, *r.Config, [32]byte{9})
	if err != nil {
		t.Fatal(err)
	}
	// Open and OpenTest have no public closer. Explicitly retire their
	// fixture too, even if an assertion fails before the first write.
	s := e.(*engine).game.s
	t.Cleanup(func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	})
	if _, ok := e.(exec.TestEngine); !ok || reflect.TypeOf(e).NumMethod() != reflect.TypeFor[exec.Engine]().NumMethod() {
		t.Fatal("wrapper lost private probes or exposed extra methods")
	}
	if h, err := exec.TestStateHash(e); err == nil || h != "" {
		t.Fatal("digest available before creation")
	}
	return e
}

func genesis(t *testing.T, e exec.Engine) exec.Outcome {
	t.Helper()
	o := e.Prepare(createRequest(), nil)
	if !o.Result.OK || o.Step == nil || o.Publish == nil || o.Publish() != nil || digest(t, e) != o.Step.StateHash {
		t.Fatal("creation did not publish the kernel digest")
	}
	return o
}

func digest(t *testing.T, e exec.Engine) string {
	t.Helper()
	h, err := exec.TestStateHash(e)
	if err != nil || h == "" {
		t.Fatal("missing frontier digest")
	}
	return h
}

func view(t *testing.T, e exec.Engine, seat string) []byte {
	t.Helper()
	r := e.Prepare(wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: seat}, nil).Result
	b, err := wire.Canonical(r)
	if err != nil || !r.OK {
		t.Fatal("view failed")
	}
	return b
}

func TestProbeWithoutSampler(t *testing.T) {
	for _, mode := range []string{"Open", "OpenManaged", "OpenTest-nil"} {
		t.Run(mode, func(t *testing.T) {
			var f exec.Factory
			var err error
			switch mode {
			case "Open":
				f, err = Open(probeSpec())
			case "OpenManaged":
				var closeChild func() error
				f, closeChild, err = OpenManaged(probeSpec())
				if err == nil {
					t.Cleanup(func() {
						if err := closeChild(); err != nil {
							t.Error(err)
						}
					})
				}
			case "OpenTest-nil":
				f, err = OpenTest(probeSpec(), nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			e := probeEngine(t, f)
			o := genesis(t, e)
			got, err := exec.TestResample(e, "A", [32]byte{})
			if err == nil || err.Error() != "UNSUPPORTED" || !reflect.DeepEqual(got, exec.TestSample{}) || digest(t, e) != o.Step.StateHash {
				t.Fatal("invented a sampler")
			}
		})
	}
}

func TestProbeRecovery(t *testing.T) {
	var retained json.RawMessage
	labels := []string{"hand:B"}
	f, err := OpenTest(probeSpec(), func(state json.RawMessage, seat string, seed [32]byte) (json.RawMessage, []string, error) {
		if string(state) != `"play"` || seat != "A" || seed != [32]byte{31: 7} {
			t.Fatal("sampler received the wrong frontier, observer or seed")
		}
		copy(state, `"blue"`)
		retained = state
		return state, labels, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	e := probeEngine(t, f)
	o := genesis(t, e)
	cp, err := e.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	replayed, restored := probeEngine(t, f), probeEngine(t, f.Isolated())
	if replayed.Replay(createRequest(), o.Result, o.Step) != nil || restored.Restore(cp, *o.Step) != nil {
		t.Fatal("failed to recover anchor")
	}
	a, b := view(t, e, "A"), view(t, e, "B")
	var effective string
	for _, world := range []exec.Engine{e, replayed, restored} {
		if digest(t, world) != o.Step.StateHash {
			t.Fatal("anchor digest drift")
		}
		got, err := exec.TestResample(world, "A", [32]byte{31: 7})
		if err != nil || !got.Resampled || !got.AlternativesExist || !got.WitnessedChange || !slices.Equal(got.ChangedPartitions, labels) {
			t.Fatal("missing change witness")
		}
		hash := digest(t, world)
		clear(retained)
		got.ChangedPartitions[0] = "edited"
		if labels[0] != "hand:B" || hash != digest(t, world) || hash == o.Step.StateHash || effective != "" && effective != hash {
			t.Fatal("aliased sampler data or inconsistent effective digest")
		}
		effective = hash
		if !bytes.Equal(a, view(t, world, "A")) || bytes.Equal(b, view(t, world, "B")) {
			t.Fatal("protected observer or opponent witness mismatch")
		}
	}
}

func TestProbeValidation(t *testing.T) {
	for _, mode := range []string{"unchanged", "protected", "outsider", "noncanonical", "unlabelled", "duplicate", "error", "panic"} {
		t.Run(mode, func(t *testing.T) {
			f, err := OpenTest(probeSpec(), func(state json.RawMessage, seat string, seed [32]byte) (json.RawMessage, []string, error) {
				switch mode {
				case "outsider":
					t.Fatal("invalid observer reached sampler")
				case "unchanged":
					return state, nil, nil
				case "noncanonical":
					return json.RawMessage(` "blue"`), []string{"hand:B"}, nil
				case "unlabelled":
					return json.RawMessage(`"blue"`), nil, nil
				case "duplicate":
					return json.RawMessage(`"blue"`), []string{"hand:B", "hand:B"}, nil
				case "error":
					clear(state)
					return nil, nil, errors.New("private error")
				case "panic":
					clear(state)
					panic("private panic")
				}
				return json.RawMessage(`"blue"`), []string{"hand:B"}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			e := probeEngine(t, f)
			o := genesis(t, e)
			before := view(t, e, "B")
			seat := "A"
			if mode == "protected" {
				seat = "B"
			}
			if mode == "outsider" {
				seat = "C"
			}
			got, err := exec.TestResample(e, seat, [32]byte{})
			if mode == "unchanged" {
				if err != nil || !reflect.DeepEqual(got, exec.TestSample{Resampled: true}) {
					t.Fatal("invented an alternative")
				}
			} else if err == nil || err.Error() != "PROVIDER_FAULT" || !reflect.DeepEqual(got, exec.TestSample{}) {
				t.Fatal("invalid sample accepted or private failure exposed")
			}
			if digest(t, e) != o.Step.StateHash || !bytes.Equal(before, view(t, e, "B")) {
				t.Fatal("anchor mutated")
			}
		})
	}
}
