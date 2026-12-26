// Overlay the same public walker probe on both clean engine pins. Keep
// identical failures visible while distinguishing them from P2 drift.
package exec_test

import (
	"crypto/sha256"
	"flag"
	"fmt"
	"testing"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/wire"
	subject "bge.invalid/games/imperium/play"
)

var controlSeed = flag.Uint64("p2.control", 0, "single Imperium seed")

func TestP2Control(t *testing.T) {
	a := gate.Adapter{Game: subject.Game(), Limits: gate.Limits{Decisions: 650, Breadth: 4096},
		Setups: []wire.Config{
			{Scenario: "standard", Seats: []string{"ann", "bob", "cid"}, Variants: wire.Fields{}},
			{Scenario: "standard", Seats: []string{"ann", "bob", "cid", "dee"}, Variants: wire.Fields{"leaders": "random"}},
			{Scenario: "standard", Seats: []string{"ann", "bob"}, Variants: wire.Fields{}},
			{Scenario: "standard", Seats: []string{"ann"}, Variants: wire.Fields{"difficulty": "mercenary"}},
		}}
	n := *controlSeed
	h := sha256.New()
	var last play.Event
	calls := 0
	r := play.Run(a, int(n%4), n, play.Options{Observe: func(e play.Event) {
		calls++
		b, err := wire.Canonical(e)
		if err != nil {
			t.Fatal(err)
		}
		h.Write(b)
		last = e
	}})
	if calls == 0 || r.Reason == "panic" {
		t.Fatal(r.Reason)
	}
	code, kind := "", ""
	if v := last.Response.Reject; v != nil {
		code = v.Code
	}
	if v := last.Request.Action; v != nil {
		kind = v.Kind
	}
	fmt.Printf("control seed %d calls %d decisions %d stop %s cmd %s %s %s %s %s digest %x\n", n, calls, r.Decisions, r.Reason, last.Request.Cmd, last.Request.Seat, last.Request.Basis, kind, code, h.Sum(nil))
}
