package paired

import (
	"bytes"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/stream"
	"bge.invalid/engine/gate/testgame"
	"bge.invalid/engine/gate/trace/journal"
	"bge.invalid/engine/plugin"
)

func TestWalk(t *testing.T) {
	for _, g := range []plugin.Game{demo.Game(), testgame.Plugin()} {
		a := gate.Adapter{Game: g, Setups: g.GateSetups}
		var buf bytes.Buffer
		if err := capture(a, 4, Seed{}, &buf); err != nil {
			t.Fatal(g.ID, err)
		}
		var term stream.Terminal
		segment, err := journal.Unpack(buf.Bytes(), &term)
		if err != nil || term.Index != 4 || term.Seq < 2 || len(term.Views) != len(a.Setups[0].Seats) || bytes.Count(segment, []byte{'\n'}) < 5 {
			t.Fatal(g.ID, "short walk")
		}
	}
}
