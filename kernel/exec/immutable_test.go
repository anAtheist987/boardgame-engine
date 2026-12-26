package exec_test

import (
	"bytes"
	"crypto/sha256"
	"flag"
	"testing"
	"time"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/im"
)

func mustOpen(t testing.TB, f exec.Factory, c wire.Config, seed [32]byte) exec.Engine {
	t.Helper()
	e, err := f.Open("g", c, seed)
	if err != nil {
		t.Fatal(err)
	}
	return e
}
func raw(t testing.TB, v any) []byte {
	t.Helper()
	b, err := wire.Canonical(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func snap(t testing.TB, e exec.Engine) []byte {
	t.Helper()
	b, err := e.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func equalProposal(t testing.TB, a, b exec.Outcome) bool {
	if a.Durable != b.Durable || (a.Publish == nil) != (b.Publish == nil) || !bytes.Equal(raw(t, a.Result), raw(t, b.Result)) {
		return false
	}
	x, y := a.Step, b.Step
	if x == nil || y == nil {
		return x == y
	}
	// RawMessage spelling matters, even when the canonical Step would match.
	return x.Seq == y.Seq && x.UndoFloor == y.UndoFloor && x.StateHash == y.StateHash && bytes.Equal(x.Random, y.Random) &&
		bytes.Equal(x.Facts, y.Facts) && bytes.Equal(x.Projections, y.Projections) && bytes.Equal(x.Issued, y.Issued) && bytes.Equal(raw(t, x.Batches), raw(t, y.Batches))
}

type paired struct {
	t                    testing.TB
	factory              exec.Factory
	cfg                  wire.Config
	seed                 [32]byte
	live, copy, restored exec.Engine
	previous             []byte
	last                 *exec.Step
	every                int64
	seen                 map[[2]string][2]wire.Response
	transcript           []byte
}

func newPair(t testing.TB, a gate.Adapter, setup int, n uint64) *paired {
	t.Helper()
	f, err := a.Factory()
	if err != nil {
		t.Fatal(err)
	}
	g, err := a.Factory()
	if err != nil {
		t.Fatal(err)
	}
	c, seed := a.Setups[setup], play.Seed(n)
	return &paired{t: t, factory: f, cfg: c, seed: seed, live: mustOpen(t, f, c, seed), copy: mustOpen(t, g.Isolated(), c, seed), every: 3, seen: make(map[[2]string][2]wire.Response)}
}
func (p *paired) check(r wire.Request, x, y exec.Outcome) {
	if !equalProposal(p.t, x, y) {
		p.t.Fatalf("%s %s at %s: different outcomes (%v vs %v)", r.Seat, r.Cmd, r.Basis, x.Result.Reject, y.Result.Reject)
	}
}
func (p *paired) propose(r wire.Request) (exec.Outcome, exec.Outcome) {
	a, b := p.live.Prepare(r, nil), p.copy.Prepare(r, nil)
	p.check(r, a, b)
	return a, b
}
func (p *paired) call(r wire.Request) wire.Response {
	key := [2]string{r.Seat, r.CommandID}
	if prior, ok := p.seen[key]; ok && r.IsWrite() {
		a, b := prior[0], prior[1]
		a.Replayed, b.Replayed = true, true
		p.check(r, exec.Outcome{Result: a}, exec.Outcome{Result: b})
		return a
	}
	a, b := p.propose(r)
	var c exec.Outcome
	if p.restored != nil {
		c = p.restored.Prepare(r, nil)
		p.check(r, a, c)
	}
	if a.Durable {
		p.seen[key] = [2]wire.Response{a.Result, b.Result}
	}
	if a.Step != nil {
		if a.Publish() != nil || b.Publish() != nil || c.Publish != nil && c.Publish() != nil {
			p.t.Fatal("publish")
		}
		data := snap(p.t, p.live)
		if !bytes.Equal(data, snap(p.t, p.copy)) || p.restored != nil && !bytes.Equal(data, snap(p.t, p.restored)) {
			p.t.Fatal("checkpoint mismatch")
		}
		if p.last != nil && (a.Step.Seq == 2 || a.Step.Seq%p.every == 0) {
			fresh := mustOpen(p.t, p.factory, p.cfg, p.seed)
			if fresh.Restore(p.previous, *p.last) != nil || fresh.Replay(r, a.Result, a.Step) != nil || !bytes.Equal(data, snap(p.t, fresh)) {
				p.t.Fatalf("restore and replay %d", a.Step.Seq)
			}
			for _, seat := range p.cfg.Seats {
				v := wire.Request{V: 1, Match: "g", Cmd: "view", Seat: seat}
				p.check(v, p.live.Prepare(v, nil), fresh.Prepare(v, nil))
			}
			// Keep executing after restore. Matching re-encodings alone
			// cannot prove that the first pack preserved a private field.
			p.restored = fresh
		}
		p.previous, p.last = data, a.Step
		h := sha256.Sum256(data)
		p.transcript = append(p.transcript, h[:]...)
	}
	h := sha256.Sum256(raw(p.t, a.Result))
	p.transcript = append(p.transcript, h[:]...)
	return a.Result
}

func demoAdapter() gate.Adapter { g := demo.Game(); return gate.Adapter{Game: g, Setups: g.GateSetups} }

var games = flag.Int("p2.games", 8, "paired games per subject (2000 for the detached gate)")
var startSeed = flag.Int("p2.first", 0, "first paired seed")

func TestImmutableWalk(t *testing.T) {
	if err := im.ProofOf[handState](); err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	totals := map[string]int{}
	end := time.Now().Add(60 * time.Second)
	count := 0
	for ; count < *games || testing.Short() && time.Now().Before(end); count++ {
		n := uint64(*startSeed + count)
		subject := &handGame{watch: true}
		for _, a := range []gate.Adapter{demoAdapter(), hands(subject)} {
			setup := int(n % uint64(len(a.Setups)))
			p := newPair(t, a, setup, n)
			res := play.Run(a, setup, n, play.Options{Call: p.call, Observe: func(e play.Event) {
				totals[e.Role]++
				if e.Response.Reject != nil && len(e.Response.Reject.RuleRef) > 0 {
					totals["cited"]++
				}
			}})
			if res.Reason != "terminal" {
				t.Fatalf("%s seed %d stopped %+v", a.Game.ID, n, res)
			}
			for k, v := range res.Coverage {
				totals[k] += v
			}
			digest.Write(p.transcript)
		}
		subject.verify(t)
	}
	if count >= 100 {
		for _, k := range []string{"control.undo", "join.any", "join.all", "kind.draft.add", "kind.draft.seal", "kind.interrupt", "stop.random", "stop.other-seat", "cited", "retry", "stale"} {
			if totals[k] == 0 {
				t.Fatal("no coverage", k)
			}
		}
	}
	t.Logf("games per title %d first %d transcript %x %v", count, *startSeed, digest.Sum(nil), totals)
}

func deal(t testing.TB, subject *handGame) *paired {
	p := newPair(t, hands(subject), 0, 33)
	if !p.call(wire.Request{V: 1, Cmd: "new", Match: "g", Seat: "A", CommandID: "create_test_deal", Game: "HANDS", Config: &p.cfg}).OK {
		t.Fatal("deal")
	}
	return p
}
func testMove(kind string, n int) wire.Request {
	r := move("A", "p1@1", kind, n)
	r.Match = "g"
	return r
}

func TestImmutableHostile(t *testing.T) {
	source := &handGame{watch: true}
	donor := deal(t, source)
	h, _ := source.first.Hands.Get("A")
	for _, kind := range []string{"identity", "retain", "plan"} {
		subject := &handGame{watch: true, reuse: true, donor: h}
		p := deal(t, subject)
		before := snap(t, p.live)
		other := p.live.Prepare(wire.Request{V: 1, Match: "g", Seat: "B", Cmd: "view"}, nil).Result
		if !other.OK || other.Data.(wire.ViewData).View.Tracks[0].Value != h.At(0)+1 {
			t.Fatal("cross-seat write")
		}
		abandoned, _ := p.propose(testMove("plan", 1))
		if abandoned.Publish == nil {
			t.Fatal("no proposal")
		}
		for i, bad := range []string{"panic", "deny"} {
			x, _ := p.propose(testMove(bad, i+2))
			code := "PROVIDER_FAULT"
			if i == 1 {
				code = "ILLEGAL"
			}
			checkCode(t, x.Result, code)
			if x.Step != nil || x.Publish != nil || !bytes.Equal(before, snap(t, p.live)) {
				t.Fatal("failed publication drift")
			}
		}
		clear(subject.buffer)
		clear(subject.input)
		clear(subject.fields)
		subject.tracks[0].Value = 999
		subject.where[0] = canary
		subject.ds[0].Key = canary
		subject.event.Fields["seat"] = canary
		r := wire.Request{V: 1, Match: "g", Seat: "A", Cmd: "expand", Basis: "p1@1"}
		v := p.call(r)
		if !v.OK {
			t.Fatal(v.Reject)
		}
		subject.node[0].Path[0].IDs[0] = canary
		if bytes.Contains(raw(t, v), []byte(canary)) || !bytes.Equal(before, snap(t, p.live)) {
			t.Fatal("retained alias")
		}
		if !p.call(testMove(kind, 4)).OK || abandoned.Publish() == nil {
			t.Fatal("incorrect publication")
		}
		if !bytes.Equal(donor.previous, snap(t, donor.live)) {
			t.Fatal("other match drift")
		}
		subject.verify(t)
	}
	source.verify(t)
	// Negative controls for an unencoded mutation and a raw replay drift.
	s := handState{}
	old := witness(&s)
	s.nonce = canary
	if old.unchanged() {
		t.Fatal("missed private mutation")
	}
	x := *donor.last
	x.Random = append([]byte(" "), x.Random...)
	if equalProposal(t, exec.Outcome{Result: wire.Failure("INTERNAL"), Step: &x}, exec.Outcome{Result: wire.Failure("INTERNAL"), Step: donor.last}) {
		t.Fatal("missed spelling")
	}
	if source.decoded == 0 || source.encoded == 0 {
		t.Fatal("missing codec coverage")
	}
}
