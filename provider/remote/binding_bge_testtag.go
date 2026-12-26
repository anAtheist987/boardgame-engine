//go:build bge_test

package remote

import (
	"encoding/json"

	rules "bge.invalid/engine/game"
	"bge.invalid/engine/kernel/exec"
)

type boundEngine = exec.TestEngine

type binding struct {
	sample func(json.RawMessage, string, [32]byte) (json.RawMessage, []string, error)
}

// OpenTest adds a Go-only sampler to the remote factory. The kernel supplies
// detached canonical state and validates the result and partition labels.
// A nil sampler leaves resampling unsupported, as with Open and OpenManaged.
func OpenTest(spec Spec, sample func(json.RawMessage, string, [32]byte) (json.RawMessage, []string, error)) (rules.Factory, error) {
	f, _, err := openManaged(spec, binding{sample: sample})
	return f, err
}

func (b binding) provider(g *game) exec.Provider[json.RawMessage] {
	if b.sample == nil {
		return g
	}
	return &sampledGame{game: g, binding: b}
}

type sampledGame struct {
	*game
	binding
}

func (g *sampledGame) TestResample(state json.RawMessage, observer string, seed [32]byte) (json.RawMessage, []string, error) {
	return g.sample(state, observer, seed)
}
