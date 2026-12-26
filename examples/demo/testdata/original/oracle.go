// Test overlay only. Give the differential access to the original rules
// without changing the shipping package or its public API.
package demo

import (
	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

type Original = provider
type Position = position

func Start(c wire.Config) (game.Fact, error) { return start(c) }
func Validate(p position, seat, key string, a wire.Action) (game.Fact, error) {
	return p.apply(seat, key, a)
}
