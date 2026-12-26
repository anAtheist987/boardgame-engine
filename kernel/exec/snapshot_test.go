package exec_test

import (
	"bytes"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

type countedState struct {
	*fixture
	saves int
	drift bool
}

func (p *countedState) Encode(s state) ([]byte, error) {
	p.saves++
	return p.fixture.Encode(s)
}

func (p *countedState) Apply(tx *exec.Tx[state], seat, key string, action wire.Action) error {
	if !p.drift {
		return p.fixture.Apply(tx, seat, key, action)
	}
	// The first fact is invisible to the actor. The second fact and its
	// projection match, but only settlement's state can replay the journal.
	p.calls++
	if err := tx.Emit(fact("increment", body{Seat: seat, Amount: int64(p.calls)})); err != nil {
		return err
	}
	if tx.Read().Amount != int64(p.calls) {
		panic("reused a different private prefix")
	}
	return tx.Emit(fact("increment", body{Seat: seat, Amount: 5}, seat))
}

func countedHost(t *testing.T) (*host, *countedState) {
	t.Helper()
	h := create(t, "serial", "A", "B")
	p := &countedState{fixture: h.g}
	h.factory = game.Bind[state](p, h.factory.Versions, "certified")
	h.e = h.fresh()
	create := h.journal[0]
	if err := h.e.Replay(create.r, create.o.Result, create.o.Step); err != nil || p.saves != 1 {
		t.Fatal("genesis", err, p.saves)
	}
	p.saves = 0
	return h, p
}

func TestCommitSnapshots(t *testing.T) {
	h, p := countedHost(t)
	r := move("A", h.basis("A"), "increment", 1)
	before := checkpoint(t, h.e)
	denied := h.e.Prepare(r, func(wire.PreviewData) string { return "ORDER_BLOCKED" })
	checkCode(t, denied.Result, "ORDER_BLOCKED")
	if p.saves != 1 || p.calls != 1 || denied.Step != nil || !bytes.Equal(before, checkpoint(t, h.e)) {
		t.Fatal("denied endpoint")
	}
	// Separate proposals never borrow speculative state from one another.
	out := h.e.Prepare(r, nil)
	if out.Step == nil || p.saves != 2 || p.calls != 3 || !bytes.Equal(before, checkpoint(t, h.e)) {
		t.Fatal("abandoned proposal")
	}
	h.write(r)
	if p.saves != 3 || p.calls != 5 || out.Publish() == nil {
		t.Fatal("expected two passes, one encode per commit")
	}
	probe := preview(move("B", "ctl.undo@2", "undo", 2))
	target := int64(1)
	probe.Action.Path = append(probe.Action.Path, wire.Step{Name: "to", Number: &target})
	checkCode(t, h.send(probe), "NOT_YOURS")
	h.write(undo("ctl.undo@2", 1, 2))
	probe.Seat = "A"
	checkCode(t, h.send(probe), "STALE_BASIS")
	checkpoint(t, h.e)
	if p.saves != 3 || h.view("A").View.Tracks[0].Value != 0 {
		t.Fatal("undo or checkpoint re-encoded a frozen state")
	}
	h.verifyReplay()
	h.restart()
}

func TestCommitSnapshotsDifferentPrivatePrefix(t *testing.T) {
	h, p := countedHost(t)
	p.drift = true
	h.write(move("A", h.basis("A"), "increment", 1))
	if p.calls != 2 || p.saves != 4 || h.view("A").View.Tracks[0].Value != 7 {
		t.Fatalf("private change masked: %d passes, %d saves", p.calls, p.saves)
	}
	h.verifyReplay()
}

func TestCommitSnapshotsStops(t *testing.T) {
	for _, k := range []string{"draw", "hidden", "interrupt", "bad", "draw-reject", "hidden-reject", "draw-fault"} {
		t.Run(k, func(t *testing.T) {
			h, p := countedHost(t)
			before := checkpoint(t, h.e)
			r := move("A", h.basis("A"), k, 1)
			h.send(preview(r))
			if p.saves != 0 {
				t.Fatal("stopped or rejected preview reached endpoint")
			}
			reply := h.send(r)
			switch k {
			case "draw", "hidden", "interrupt":
				if !reply.OK || p.saves != 1 {
					t.Fatalf("settlement: %+v, saves %d", reply.Reject, p.saves)
				}
				h.verifyReplay()
				return
			case "bad":
				checkCode(t, reply, "ILLEGAL")
			default:
				checkCode(t, reply, "PROVIDER_FAULT")
			}
			if p.saves != 0 || !bytes.Equal(before, checkpoint(t, h.e)) {
				t.Fatal("rejection changed the frontier")
			}
		})
	}
}

// Infer the token type without naming it. Its zero value has no authority.
func zeroToken[T any](bind func(exec.Provider[handState], game.Versions, string, T) exec.Factory, p *handGame, v game.Versions) exec.Factory {
	var zero T
	return bind(p, v, "certified", zero)
}

func TestImmutableBinderAndSnapshots(t *testing.T) {
	for _, mode := range []string{"game", "isolated", "kernel", "inferred-zero"} {
		t.Run(mode, func(t *testing.T) {
			p := &handGame{reuse: true}
			a := hands(p)
			f, err := a.Factory()
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "kernel":
				f = exec.Bind[handState](p, f.Versions, f.Privacy)
			case "isolated":
				f = f.Isolated()
			case "inferred-zero":
				f = zeroToken(exec.BindProven[handState], p, f.Versions)
			}
			cfg := a.Setups[0]
			e := mustOpen(t, f, cfg, [32]byte{})
			start := wire.Request{V: 1, Cmd: "new", Match: "g", Seat: "A", CommandID: "create_test_deal", Game: "HANDS", Config: &cfg}
			if out := e.Prepare(start, nil); out.Step == nil || out.Publish() != nil || p.encoded != 1 {
				t.Fatal("setup")
			}
			p.encoded, p.decoded = 0, 0
			if out := e.Prepare(testMove("plan", 1), nil); out.Step == nil || out.Publish() != nil {
				t.Fatal("plan", out.Result.Reject)
			}
			if p.encoded != 1 || mode == "game" && p.decoded != 1 || mode != "game" && p.decoded != 14 {
				t.Fatalf("encodes %d decodes %d", p.encoded, p.decoded)
			}
		})
	}
}
