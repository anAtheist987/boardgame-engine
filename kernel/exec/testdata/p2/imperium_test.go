package exec_test

import (
	"crypto/sha256"
	"flag"
	"testing"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/im"
	"bge.invalid/games/imperium/model"
	subject "bge.invalid/games/imperium/play"
)

var retainP2 = flag.Bool("p2.retain", false, "independently retain all Imperium reductions and decodes")

func imperium() gate.Adapter {
	return gate.Adapter{Game: subject.Game(), Limits: gate.Limits{Decisions: 650, Breadth: 4096},
		Setups: []wire.Config{
			{Scenario: "standard", Seats: []string{"ann", "bob", "cid"}, Variants: wire.Fields{}},
			{Scenario: "standard", Seats: []string{"ann", "bob", "cid", "dee"}, Variants: wire.Fields{"leaders": "random"}},
			{Scenario: "standard", Seats: []string{"ann", "bob"}, Variants: wire.Fields{}},
			{Scenario: "standard", Seats: []string{"ann"}, Variants: wire.Fields{"difficulty": "mercenary"}},
		}}
}
func TestP2Imperium(t *testing.T) {
	if err := im.ProofOf[model.State](); err != nil {
		t.Fatal(err)
	}
	a := imperium()
	for i := range *games {
		n := uint64(i + *startSeed)
		setup := int(n % uint64(len(a.Setups)))
		p := newPair(t, a, setup, n)
		// The third engine uses the experimental helper, first at genesis
		// then after each checkpoint plus tail. Both references keep the
		// original title codec, including its private invariant check.
		var audit *subject.P2Audit
		if *retainP2 {
			audit = new(subject.P2Audit)
		}
		p.factory = subject.P2Factory(audit)
		p.restored = mustOpen(t, p.factory, p.cfg, p.seed)
		p.every = 16
		calls := 0
		r := play.Run(a, setup, n, play.Options{Call: p.call, Observe: func(e play.Event) {
			calls++
			if e.Role == "foreign" && e.Response.ExitCode() != 4 {
				t.Logf("foreign probe %s %s %s exit %d reject %+v", e.Request.Seat, e.Request.Basis, e.Request.Action.Kind, e.Response.ExitCode(), e.Response.Reject)
			}
			if e.Response.ExitCode() == 1 {
				t.Logf("%s %s %+v", e.Role, e.Request.Cmd, e.Response.Reject)
			}
		}})
		if r.Reason != "terminal" {
			t.Fatalf("seed %d calls %d stop %+v", n, calls, r)
		}
		if audit != nil {
			count := audit.Verify()
			if count <= 0 {
				t.Fatal("retained state drift")
			}
			t.Logf("retained %d reductions and decodes", count)
		}
		t.Logf("seed %d seats %d decisions %d calls %d transcript %x", n, len(p.cfg.Seats), r.Decisions, calls, sha256.Sum256(p.transcript))
	}
}
