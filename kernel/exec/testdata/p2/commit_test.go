package exec_test

import (
	"testing"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

func BenchmarkP2(b *testing.B) {
	for _, a := range []gate.Adapter{demoAdapter(), hands(new(handGame)), imperium()} {
		a.Limits.Decisions = 1
		var create, write wire.Request
		res := play.Run(a, 0, 0, play.Options{Observe: func(e play.Event) {
			switch e.Role {
			case "new":
				create = e.Request
			case "write":
				write = e.Request
			}
		}})
		if write.Cmd != "commit" {
			b.Fatalf("%s first write: %+v", a.Game.ID, res)
		}
		b.Log(a.Game.ID, write.Seat, write.Action.Kind)
		for _, mode := range []string{"copy", "shared"} {
			b.Run(a.Game.ID+"/"+mode, func(b *testing.B) {
				f, err := a.Factory()
				if err != nil {
					b.Fatal(err)
				}
				if mode == "copy" {
					f = f.Isolated()
				}
				e := mustOpen(b, f, a.Setups[0], play.Seed(0))
				if o := e.Prepare(create, nil); o.Step == nil || o.Publish() != nil {
					b.Fatal("setup")
				}
				exec.P2Benchmark(b, func() {
					if o := e.Prepare(write, nil); o.Step == nil || !o.Result.OK {
						b.Fatal("commit")
					}
				})
			})
		}
	}
}
