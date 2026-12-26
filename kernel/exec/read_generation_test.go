package exec_test

import (
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"testing"
)

// A mutable graph always takes the copying path, regardless of privacy.
// Poison each decoder buffer and each read, then cross an Emit.
type repeatedReads struct {
	fixture
	saves, loads, passes int
}

func (p *repeatedReads) Encode(s state) ([]byte, error) { p.saves++; return p.fixture.Encode(s) }
func (p *repeatedReads) Decode(b []byte) (state, error) {
	p.loads++
	s, err := p.fixture.Decode(b)
	clear(b)
	return s, err
}
func (p *repeatedReads) Apply(tx *exec.Tx[state], seat, key string, a wire.Action) error {
	p.passes++
	p.loads = 0
	for gen := range 3 {
		for range 3 {
			s := tx.Read()
			if s.Draft[seat] != 0 || s.Amount != int64(gen) {
				panic("aliased or stale read")
			}
			s.Draft[seat] = 99
		}
		want := gen // Read the head for free, then one save per new value.
		if p.passes == 2 {
			want = 2 // The matching settlement reuses both frozen generations.
		}
		if p.saves != want || p.loads != 3*(gen+1) {
			panic("codec budget")
		}
		if gen == 2 {
			break
		}
		if err := tx.Emit(fact("increment", body{Seat: seat, Amount: 1}, seat)); err != nil {
			return err
		}
	}
	return nil
}
func TestRepeatedReadGeneration(t *testing.T) {
	h := create(t, "serial", "A")
	p := new(repeatedReads)
	h.factory = exec.Bind[state](p, h.factory.Versions, "certified")
	h.e = h.fresh()
	create := h.journal[0]
	if err := h.e.Replay(create.r, create.o.Result, create.o.Step); err != nil {
		t.Fatal(err)
	}
	p.saves = 0
	if r := h.send(move("A", h.basis("A"), "increment", 1)); !r.OK || h.view("A").View.Tracks[0].Value != 2 {
		t.Fatalf("generation failure %+v", r.Reject)
	}
	if p.passes != 2 || p.saves != 2 {
		t.Fatalf("passes %d, saves %d", p.passes, p.saves)
	}
}
