// Package testroom supplies stationary seats for operator tests.
package testroom

import (
	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/plugin"
	"encoding/json"
	"errors"
)

type room struct{}

func (room) Setup(tx *exec.Tx[bool], _ wire.Config) error {
	return tx.Emit(exec.Fact{Kind: "open", Ver: 1, RuleRef: wire.Refs{"ROOM:setup#1"}, Audience: []string{}, Body: []byte("{}")})
}
func (room) Reduce(ready bool, f exec.Fact) (bool, error) {
	if ready || f.Kind != "open" {
		return false, errors.New("unexpected room fact")
	}
	return true, nil
}
func (room) Decisions(bool, string) ([]exec.Decision, error) { return nil, nil }
func (room) Expand(bool, string, string, string, wire.Path, *string) (wire.ActionNode, error) {
	return wire.ActionNode{}, errors.New("no moves")
}
func (room) Apply(*exec.Tx[bool], string, string, wire.Action) error { return errors.New("no moves") }
func (room) Observe(bool, string) (wire.View, error)                 { return wire.View{}, nil }
func (room) Status(ready bool, _ string) (exec.Status, error) {
	return exec.Status{Terminal: ready}, nil
}
func (room) Redact(exec.Fact, string) (*wire.VisibleEvent, error) { return nil, nil }
func (room) Allow(string, string, wire.Fields) bool               { return false }
func (room) Encode(s bool) ([]byte, error)                        { return json.Marshal(s) }
func (room) Decode(b []byte) (bool, error)                        { var s bool; err := json.Unmarshal(b, &s); return s, err }

func Factory() exec.Factory {
	return exec.Bind[bool](room{}, kernel.Versions{
		Game: "ROOM", GameBuild: "room-v1", ProviderBuild: "room-provider-v1",
		Data: "room-data-v1", Index: "room-index-v1", Ledger: "room-ledger-v1",
		Storage: "storage-v1", Canon: kernel.CanonVersion, RNG: kernel.RNGVersion,
	}, "uncertified")

}
func Game() plugin.Game {
	return plugin.Game{ID: "ROOM", Load: func(string) (exec.Factory, error) { return Factory(), nil }}
}
