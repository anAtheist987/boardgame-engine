package play_test

import (
	"testing"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/gate/testgame"
	"bge.invalid/engine/wire"
)

func adapter() gate.Adapter {
	return gate.Adapter{Game: testgame.Plugin(), Setups: []wire.Config{testgame.Config()}}
}
func TestWalk(t *testing.T) {
	for _, audit := range []bool{false, true} {
		r := play.Run(adapter(), 0, 1, play.Options{Audit: audit, Observe: func(e play.Event) {
			if e.Response.ExitCode() == 1 {
				t.Log(e.Role, e.Request.Cmd, e.Response.Reject.Code)
			}
		}})
		if r.Reason != "terminal" {
			t.Fatal(r)
		}
		t.Log(r)
	}
}
