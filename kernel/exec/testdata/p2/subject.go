// Test-only overlay in the scratch Imperium module.
package play

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"

	"bge.invalid/engine/game"
	"bge.invalid/games/imperium/model"
	"bge.invalid/games/imperium/rules"
)

type experimental struct {
	provider
	audit *P2Audit
}
type P2Audit struct {
	held    []model.State
	digests [][32]byte
}

func independentP2(s model.State) [32]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("%#v", s)))
}
func (a *P2Audit) retain(s model.State) {
	if a != nil {
		a.held = append(a.held, s)
		a.digests = append(a.digests, independentP2(s))
	}
}
func (a *P2Audit) Verify() int {
	for i, s := range a.held {
		if independentP2(s) != a.digests[i] {
			return -1
		}
	}
	return len(a.held)
}

func (p experimental) Reduce(s model.State, f game.Fact) (model.State, error) {
	p.audit.retain(s)
	next, err := p.provider.Reduce(s, f)
	p.audit.retain(next)
	return next, err
}

func codecP2() game.Codec[snapshot] {
	return game.Persistent(func(s snapshot) error {
		if s.Version != model.Schema || s.State.Version != model.Schema {
			return errors.New("wrong schema")
		}
		return rules.Check(s.State)
	})
}
func (p experimental) Encode(s model.State) ([]byte, error) {
	b, err := codecP2().Encode(snapshot{model.Schema, s})
	want, e := p.provider.Encode(s)
	if e != nil || err != nil || !bytes.Equal(b, want) {
		return nil, errors.New("Imperium codec drift")
	}
	return b, nil
}
func (p experimental) Decode(b []byte) (model.State, error) {
	d, err := codecP2().Decode(b)
	p.audit.retain(d.State)
	return d.State, err
}
func P2Factory(a *P2Audit) game.Factory {
	f, err := Game().Load("")
	if err != nil {
		panic(err)
	}
	return game.Bind[model.State](experimental{audit: a}, f.Versions, f.Privacy)
}
