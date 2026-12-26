package play

import (
	"bge.invalid/engine/wire"
	"testing"
)

func TestForeignUndo(t *testing.T) {
	w := walker{match: "m", seats: []string{"A", "B", "C"}}
	prompt := turn{"B", "p1@7", "ordered"}
	undo := turn{"A", "ctl.undo@7", "control"}
	r := w.req("preview", undo.seat, undo.basis)
	r.Action = &wire.Action{Kind: "undo"}
	probe := w.foreign(r, undo, prompt)
	if probe.Cmd != "expand" || probe.Basis != prompt.basis || probe.Seat != "C" || probe.Action != nil || probe.Path == nil {
		t.Fatal(probe)
	}
	if r.Seat != "A" || r.Basis != undo.basis || r.Action.Kind != "undo" {
		t.Fatal("owner changed")
	}
	r = w.req("preview", prompt.seat, prompt.basis)
	r.Action = &wire.Action{Kind: "play"}
	if got := w.foreign(r, prompt, turn{"A", "p2@1", "ordered"}); got.Cmd != "preview" || got.Action != r.Action || got.Seat != "C" || got.Basis != r.Basis {
		t.Fatal(got)
	}
}
