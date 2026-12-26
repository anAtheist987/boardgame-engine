package bench

import (
	"fmt"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

type cost struct{ Objects, Bytes int64 }

const tolerance = 10 // percent above the committed baseline
func (limit cost) accepts(x cost) bool {
	return x.Objects*100 <= limit.Objects*(100+tolerance) && x.Bytes*100 <= limit.Bytes*(100+tolerance)
}

type workload struct {
	factory exec.Factory
	config  wire.Config
	action  wire.Action
}

var workloads = []workload{{
	demo.Factory(),
	wire.Config{Scenario: "single", Seats: []string{"A"}, Variants: wire.Fields{}},
	wire.Action{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}},
}}

// Prepare includes candidate creation, confirmation, receipt construction
// and reply detachment. Never publish the measured outcome: each call starts
// from exactly the same issued prompt, including commit.
func (w workload) setup(t testing.TB) (exec.Engine, []Job) {
	t.Helper()
	cfg := w.config
	e, err := w.factory.Open("lab", cfg, [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	seat := cfg.Seats[0]
	genesis := e.Prepare(wire.Request{V: 1, Cmd: "new", Seat: seat, Match: "lab", Game: w.factory.Versions.Game, CommandID: "bench_create_0001", Config: &cfg}, nil)
	if !genesis.Result.OK || genesis.Publish == nil || genesis.Publish() != nil {
		t.Fatal("failed to create match")
	}
	p := genesis.Result.Data.(wire.ViewData).View.Prompts[0]
	q := wire.Request{V: 1, Cmd: "commit", Seat: seat, Match: "lab", CommandID: "bench_commit_0002", Basis: fmt.Sprintf("%s@%d", p.ID, p.Ver), Action: &w.action}
	return e, operations(q, Recipe{})
}
func hot(e exec.Engine, q wire.Request) func(*testing.B) {
	return func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			o := e.Prepare(q, nil)
			if !o.Result.OK || o.Result.Replayed || o.Durable != q.IsWrite() || (o.Publish != nil) != q.IsWrite() {
				b.Fatal("unexpected operation result")
			}
		}
	}
}
func BenchmarkPrepare(b *testing.B) {
	for _, w := range workloads {
		e, jobs := w.setup(b)
		for _, j := range jobs {
			b.Run(w.factory.Versions.Game+"/"+j.Name, hot(e, j.Request))
		}
	}
}

// Go 1.25 linux/amd64, coreperf-alloc2 (split). Time never gates CI.
var ceilings = map[string]cost{
	"DEMO/view": {626, 26464}, "DEMO/expand": {690, 26617},
	"DEMO/preview": {757, 31511}, "DEMO/commit": {1996, 93295},
	"TESTGAME/view": {918, 37720}, "TESTGAME/expand": {1021, 46480},
	"TESTGAME/preview": {3967, 193479}, "TESTGAME/commit": {12934, 581163},
}

func TestAllocationCeilings(t *testing.T) {
	for _, w := range workloads {
		e, jobs := w.setup(t)
		for _, j := range jobs {
			name := w.factory.Versions.Game + "/" + j.Name
			t.Run(name, func(t *testing.T) {
				result := testing.Benchmark(hot(e, j.Request))
				got := cost{result.AllocsPerOp(), result.AllocedBytesPerOp()}
				if limit, ok := ceilings[name]; !ok || !limit.accepts(got) {
					t.Errorf("%s %+v exceeds %+v + %d%%", name, got, limit, tolerance)
				}
			})
		}
	}
}
func TestTolerance(t *testing.T) {
	c := cost{100, 1000}
	if !c.accepts(cost{110, 1100}) || c.accepts(cost{111, 1000}) || c.accepts(cost{100, 1101}) {
		t.Fatal("independent inclusive allocation/byte bounds")
	}
}
