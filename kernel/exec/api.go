package exec

import (
	"encoding/json"

	"bge.invalid/engine/internal/stateproof"
	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

// Fact is a private closed variant. Reduce must reject unknown kind/version,
// malformed body and illegal transitions. Empty Audience means internal.
type Fact struct {
	Kind     wire.ID         `json:"kind"`
	Ver      wire.Pos        `json:"ver"`
	RuleRef  wire.Refs       `json:"ruleRef"`
	Audience []wire.ID       `json:"audience"`
	Body     json.RawMessage `json:"body"`
}

// Status supplies visible guidance and an explicit terminal invariant.
// Shared binds the common state during independent collection.
type Status struct {
	Where, WaitingOn []wire.ID
	Terminal, Amend  bool
	Shared           string
}

// Provider owns a private state S. The zero S is the starting point for
// reduction of the first genesis fact. Only Emit advances that state.
type Provider[S any] interface {
	Setup(tx *Tx[S], config wire.Config) error
	Decisions(state S, seat string) ([]Decision, error)
	Expand(state S, seat, key, basis string, path wire.Path, cursor *string) (wire.ActionNode, error)
	Apply(tx *Tx[S], seat, key string, action wire.Action) error
	Reduce(state S, fact Fact) (S, error)
	Observe(state S, seat string) (wire.View, error)
	Status(state S, seat string) (Status, error)
	Redact(fact Fact, seat string) (*wire.VisibleEvent, error)
	Allow(namespace, kind string, fields wire.Fields) bool
	Encode(state S) ([]byte, error)
	Decode(data []byte) (S, error)
}

// Reject is for definitive cited game denials. Empty slot means no slot.
// Other errors are private faults.
func Reject(code, slot string, refs wire.Refs) error { return denial{code, slot, refs} }

type denial struct {
	code, slot string
	refs       wire.Refs
}

func (d denial) Error() string { return "rule rejection" }

// Tx is scoped to a single call. Never retain the transaction or its reads.
type Tx[S any] struct {
	read     func() S
	emit     func(Fact) error
	draw     func(wire.Pos, wire.Refs) (wire.Nat, error)
	boundary func(wire.Stop) error
	join     func(bool) (Window, error)
}

func (t *Tx[S]) Read() S                                           { return t.read() }
func (t *Tx[S]) Emit(f Fact) error                                 { return t.emit(f) }
func (t *Tx[S]) Draw(n wire.Pos, refs wire.Refs) (wire.Nat, error) { return t.draw(n, refs) }
func (t *Tx[S]) Boundary(stop wire.Stop) error                     { return t.boundary(stop) }
func (t *Tx[S]) Join(pass bool) (Window, error)                    { return t.join(pass) }

// Step mirrors the authority journal. All RawMessage fields are non-null
// canonical JSON. Facts and Random are arrays. Never return Step to clients.
type Step struct {
	Seq         int64                          `json:"seq"`
	UndoFloor   int64                          `json:"undoFloor"`
	StateHash   string                         `json:"stateHash"`
	Facts       json.RawMessage                `json:"facts"`
	Random      json.RawMessage                `json:"random"`
	Issued      json.RawMessage                `json:"issued"`
	Projections json.RawMessage                `json:"projections"`
	Batches     map[string][]wire.VisibleEvent `json:"batches"`
}

// Outcome is a detached proposal. Call Publish only after a successful sync.
// A durable denial has a nil Step and does not need publication.
type Outcome struct {
	Result  wire.Response
	Step    *Step
	Durable bool
	Publish func() error
}

// Engine is private to the host. All calls use the same match lock.
type Engine interface {
	Pins() kernel.Versions
	Check(r wire.Request) string
	Prepare(r wire.Request, confirm func(wire.PreviewData) string) Outcome
	Ready(seat string, after *wire.Nat) (bool, string)
	Replay(r wire.Request, result wire.Response, step *Step) error
	Checkpoint() ([]byte, error)
	Restore(payload []byte, at Step) error
}

type Factory struct {
	Versions kernel.Versions
	Privacy  string
	Open     func(match string, config wire.Config, seed [32]byte) (Engine, error)
}

// Isolated forces detached inputs even when Bind proved the state immutable.
// Wrap the opener so registration decorators and pins stay intact.
func (f Factory) Isolated() Factory {
	open := f.Open
	if open != nil {
		f.Open = func(match string, cfg wire.Config, seed [32]byte) (Engine, error) {
			e, err := open(match, cfg, seed)
			if bound, ok := e.(interface{ isolate() }); ok && err == nil {
				bound.isolate()
			}
			return e, err
		}
	}
	return f
}

// Bind always isolates inputs. Open sets the match-specific Config pin.
func Bind[S any](provider Provider[S], versions kernel.Versions, privacy string) Factory {
	return BindProven(provider, versions, privacy, stateproof.Token[S]{})
}

// BindProven accepts only the engine's type-specific proof token.
func BindProven[S any](provider Provider[S], versions kernel.Versions, privacy string, proof stateproof.Token[S]) Factory {
	share := proof.Valid()
	return Factory{Versions: versions, Privacy: privacy, Open: func(match string, c wire.Config, seed [32]byte) (Engine, error) {
		return open(provider, versions, privacy, match, c, seed, share)
	}}
}
