package main

import (
	"bge.invalid/engine/bgecmd"
	"bge.invalid/engine/game"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/wire"
)

func config() wire.Config {
	return wire.Config{Scenario: "duel", Seats: []string{"A", "B"}, Variants: wire.Fields{}}
}

func spec() game.Spec[state] {
	reduce, redact := game.FactHandlers[state](start(), pick(), guess())
	return game.Spec[state]{
		Setup: setup, Turn: turn, Grammar: &game.Grammar[state]{Next: next}, Apply: apply,
		Reduce: reduce, Codec: game.Plain(check),
		Observe: observe, Redact: redact,
		Shapes: []game.Shape{
			{Namespace: "panel", Kind: "mark", Fields: []game.Field{{Name: "value", Check: game.OneOf("sun", "moon")}}},
			{Namespace: "event", Kind: "hit"}, {Namespace: "event", Kind: "miss"},
		},
	}
}

func factory() game.Factory {
	return bind(spec(), "guess-v1")
}

func bind(rules game.Spec[state], build string) game.Factory {
	p, err := game.Define(rules)
	if err != nil {
		panic(err)
	}
	return game.Bind(p, game.Versions{Game: "GUESS", GameBuild: build, ProviderBuild: "rules-v1", Data: "data-v1",
		Index: "index-v1", Ledger: "ledger-v1", Storage: "storage-v1", Canon: game.CanonVersion, RNG: game.RNGVersion}, "uncertified")
}

func main() {
	bgecmd.Main(plugin.Game{ID: "GUESS", GateSetups: []wire.Config{config()},
		Load: func(string) (game.Factory, error) { return factory(), nil }})
}
