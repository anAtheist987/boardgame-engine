package cli

import (
	"os"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/game"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/conformance"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/testgame"
	"bge.invalid/engine/plugin"
)

// Main preserves the standalone bgegate catalog and command surface.
func Main() { os.Exit(run(os.Args[1:])) }

func standalone() command {
	c, err := compose("", []plugin.Game{demo.Game(), testgame.Plugin()})
	if err != nil {
		panic(err)
	}
	c.fixtures = &fixtures{flags, allowed, partitions, wrap}
	return c
}

func run(args []string) int { return standalone().run(args, os.Stdout, os.Stderr) }

func wrap(a *gate.Adapter, p evidence.Plan, codec *[]evidence.Row) {
	if p.Pins.Game != "TESTGAME" {
		return
	}
	a.Game.Load = func(string) (game.Factory, error) {
		if p.Gate == "privacy" {
			return marked(p.Variant), nil
		}
		c := conformance.Codec[testgame.State]{Provider: subject(p.Variant), Record: func(r evidence.Row) { *codec = append(*codec, r) }}
		return game.Bind[testgame.State](c, testgame.Versions(), "uncertified"), nil
	}
}
