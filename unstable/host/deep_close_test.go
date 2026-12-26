//go:build bge_test

package host

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/table"
)

// Keep the two-seat test provider in its reversible ordered stretch.
// Only a replay, never a checkpoint restore or a read, calls Reduce.
type longStretch struct {
	sampleProvider
	reduced int
}

func (p *longStretch) Reduce(s sampleState, _ exec.Fact) (sampleState, error) {
	p.reduced++
	s.Turn = 1
	s.Roll++
	return s, nil
}

func TestRecoveredTailClosesAtHead(t *testing.T) {
	open := func(t *testing.T, dir string) (*Server, *longStretch) {
		s := openServer(t, dir)
		p := new(longStretch)
		if s.Register(exec.Bind[sampleState](p, probeFactory(&probeEngine{}).Versions, "uncertified")) != nil {
			t.Fatal("register")
		}
		return s, p
	}
	source, _ := open(t, t.TempDir())
	q := newRequest()
	q.Config.Seats = []string{"A", "B"}
	phaseOK(t, source.Handler(principal(t, source)), q)
	if source.TestCheckpoint("m1") != nil {
		t.Fatal("checkpoint")
	}
	src := source.slot("m1").dir
	read := func(dir, name string) []byte {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal("read fixture")
		}
		return b
	}
	cp, idx := read(src, "checkpoint.json"), read(src, "rules.idx")
	for i := range 33 {
		sampleCommit(t, source, fmt.Sprintf("step%d", i))
	}
	if source.Close() != nil {
		t.Fatal("close")
	}
	log := bytes.SplitAfter(read(src, "rules.jsonl"), []byte{'\n'})
	if len(log) != 35 {
		t.Fatal("source length")
	}

	for n := 0; n <= 33; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			root := t.TempDir()
			s, p := open(t, root)
			dir := s.slot("m1").dir
			if os.MkdirAll(dir, 0700) != nil {
				t.Fatal("fixture")
			}
			journal := bytes.Join(log[:n+1], nil)
			for name, data := range map[string][]byte{"checkpoint.json": cp, "rules.idx": idx, "rules.jsonl": journal} {
				if os.WriteFile(filepath.Join(dir, name), data, 0600) != nil {
					t.Fatal("fixture")
				}
			}
			probe := func(s *Server, p *longStretch, want int) []byte {
				var transcript []byte
				for _, seat := range []string{"A", "B"} {
					g, code := s.Grant(table.Binding{Seat: seat, Match: "m1", Role: table.Principal}, time.Minute)
					if code != "" {
						t.Fatal("grant")
					}
					for _, op := range []string{"view", "log"} {
						r := phaseOK(t, s.Handler(g), wire.Request{V: 1, Cmd: op, Seat: seat, Match: "m1"})
						raw, err := wire.Canonical(r)
						if err != nil {
							t.Fatal("canonical")
						}
						transcript = append(transcript, raw...)
					}
				}
				if p.reduced != want || s.Close() != nil {
					t.Fatalf("got %d reductions, want %d", p.reduced, want)
				}
				if !bytes.Equal(read(dir, "rules.jsonl"), journal) {
					t.Fatal("recovery wrote log")
				}
				return transcript
			}
			first := probe(s, p, n)
			s, p = open(t, root)
			if !bytes.Equal(first, probe(s, p, 0)) {
				t.Fatal("head restore drift")
			}
			for _, name := range []string{"rules.clean", "checkpoint.json", "rules.idx"} {
				if os.Remove(filepath.Join(dir, name)) != nil {
					t.Fatal("delete")
				}
			}
			s, p = open(t, root)
			if !bytes.Equal(first, probe(s, p, n+1)) {
				t.Fatal("full replay drift")
			}
		})
	}
}
