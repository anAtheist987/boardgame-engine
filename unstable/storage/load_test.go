//go:build storage_load

package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"testing"
	"time"

	"bge.invalid/engine/kernel/wire"
)

const (
	loadWrites   = 5000
	loadFrontier = loadWrites / 32 * 32
	loadSamples  = 20
)

var loadNow = time.Now

// A advances a private counter, B sees only creation. No real Provider or seed.
func loadRecord(t *testing.T, seq int64) Record {
	create, r, _, _ := fixture(t)
	if seq == 1 {
		r = create
	} else {
		r.Request.Basis = fmt.Sprintf("p1@%d", seq-1)
	}
	r.Request.CommandID = fmt.Sprintf("advance_%016d", seq)
	refs := wire.Refs{"DEMO:rules#1"}
	view := wire.View{
		Tracks:  []wire.Track{{ID: "counter", Value: seq, Max: loadWrites + 1}},
		Prompts: []wire.Prompt{{ID: "p1", Seat: "A", Ver: seq, Join: "ordered", Tags: []string{"forced"}, RuleRef: refs}},
	}
	hash, err := wire.Digest(view)
	if err != nil {
		t.Fatal(err)
	}
	r.Result.Rev = seq
	r.Result.Now = wire.Now{Yours: []string{"p1"}, Where: []string{"play"}}
	r.Result.Receipt = &wire.CommitReceipt{CommandID: r.Request.CommandID, Rev: seq, Events: [2]int64{seq, seq}, ViewHash: hash}
	e := wire.VisibleEvent{Kind: "advance", Source: "engine", RuleRef: refs, Fields: wire.Fields{"to": seq}}
	if seq == 1 {
		r.Result.Data = wire.ViewData{View: view, Privacy: "uncertified"}
	} else {
		r.Result.Data = wire.WriteData{View: view, Events: []wire.StreamEvent{{EventID: seq, Rev: seq, Event: e}}}
	}
	r.Step.Seq = seq
	r.Step.Batches["A"] = []wire.VisibleEvent{e}
	r.Step.StateHash = digest([]byte(fmt.Sprint(seq)))
	r.Step.Facts = []byte(fmt.Sprintf(`[{"audience":["A"],"body":{"from":%d,"to":%d},"kind":"advance","ruleRef":["DEMO:rules#1"],"ver":1}]`, seq-1, seq))
	r.Step.Issued = []byte(fmt.Sprintf(`["p1@%d"]`, seq))
	r.Step.Projections = []byte(fmt.Sprintf(`{"A":"%s"}`, hash))
	return r
}

// The parent builds the log once. Each child times its first Open before any
// diagnostic reads. Process launch, checks below Open and Close are excluded.
func TestColdRecovery(t *testing.T) {
	if n := len(os.Args); n >= 4 && os.Args[n-3] == "--" && os.Args[n-2] == "sample" {
		sample := loadSample(t, os.Args[n-1])
		if err := json.NewEncoder(os.Stdout).Encode(sample); err != nil {
			t.Fatal(err)
		}
		return
	}
	dir := t.TempDir()
	s := openTest(t, dir, hooks())
	for seq := int64(1); seq <= loadWrites; seq++ {
		appendTest(t, s, loadRecord(t, seq))
		if seq%32 == 0 {
			if err := s.Checkpoint([]byte(fmt.Sprint(seq))); err != nil {
				t.Fatal(err)
			}
		}
	}
	closeTest(t, s)
	log := readFile(t, dir, "rules.jsonl")
	cp := readFile(t, dir, "checkpoint.json")
	t.Logf("%s %s/%s GOMAXPROCS=%d writes=%d checkpoint=%d tail=%d samples=%d", runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0), loadWrites, loadFrontier, loadWrites-loadFrontier, loadSamples)
	t.Logf("journal=%d bytes %s checkpoint=%d bytes %s", len(log), digest(log), len(cp), digest(cp))
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	times := map[string][]time.Duration{}
	for i := range loadSamples {
		cmd := exec.Command(exe, "-test.run=^TestColdRecovery$", "--", "sample", dir)
		out, err := cmd.CombinedOutput()
		var sample map[string]time.Duration
		if err != nil || json.NewDecoder(bytes.NewReader(out)).Decode(&sample) != nil {
			t.Fatalf("sample %d: %v %s", i+1, err, out)
		}
		for k, d := range sample {
			times[k] = append(times[k], d)
		}
	}
	for _, k := range []string{"Open", "toPins", "restore", "tail", "reduce", "serialDecode", "serialValidate", "serialIndexes"} {
		ds := times[k]
		if len(ds) != loadSamples {
			t.Fatalf("missing %s samples", k)
		}
		slices.Sort(ds)
		rank := func(p int) time.Duration { return ds[(p*len(ds)+99)/100-1] }
		t.Logf("%-15s P50=%v P95=%v", k, rank(50), rank(95))
	}
	if !bytes.Equal(log, readFile(t, dir, "rules.jsonl")) || !bytes.Equal(cp, readFile(t, dir, "checkpoint.json")) {
		t.Fatal("Open changed fixture")
	}
}

func loadSample(t *testing.T, dir string) map[string]time.Duration {
	var start, pins, restored time.Time
	var state, replayed int64
	var reduce time.Duration
	h := Recovery{
		CheckPins: func(p Pins) error {
			create, _, _, _ := fixture(t)
			if !pins.IsZero() || p != create.Genesis.Pins {
				t.Fatal("pin mismatch or repeated check")
			}
			pins = loadNow()
			return nil
		},
		Restore: func(create, at Record, payload []byte) error {
			if pins.IsZero() || !restored.IsZero() || create.Genesis == nil || create.Step.Seq != 1 ||
				json.Unmarshal(payload, &state) != nil || state != loadFrontier || at.Step.Seq != state || digest(payload) != at.Step.StateHash {
				t.Fatal("bad checkpoint frontier")
			}
			restored = loadNow()
			return nil
		},
		Replay: func(r Record) error {
			begin := loadNow()
			var facts []fact
			var body struct{ From, To int64 }
			if restored.IsZero() || r.Step == nil || json.Unmarshal(r.Step.Facts, &facts) != nil || len(facts) != 1 ||
				facts[0].Kind != "advance" || facts[0].Ver != 1 || json.Unmarshal(facts[0].Body, &body) != nil ||
				body.From != state || body.To != state+1 || r.Step.Seq != body.To {
				t.Fatal("bad tail transition")
			}
			state = body.To
			hash, err := wire.Digest(state)
			if err != nil || hash != r.Step.StateHash {
				t.Fatal("bad state digest")
			}
			replayed++
			reduce += loadNow().Sub(begin)
			return nil
		},
	}
	start = loadNow()
	s, err := Open(dir, "m1", h)
	end := loadNow()
	if err != nil {
		t.Fatal(err)
	}
	defer closeTest(t, s)
	if state != loadWrites || replayed != loadWrites-loadFrontier || len(s.dedupe) != loadWrites || len(s.offsets) != loadWrites {
		t.Fatal("incomplete recovery")
	}
	for _, seq := range []int64{1, 32, 2500, loadFrontier, loadFrontier + 1, loadWrites} {
		want := loadRecord(t, seq)
		checkRetry(t, s, want)
	}
	a, err := s.Rows("A")
	if err != nil || len(a) != loadWrites {
		t.Fatal("A index", err)
	}
	b, err := s.Rows("B")
	if err != nil || !slices.Equal(b, []Row{{Offset: 0, Seq: 1, Events: 1}}) {
		t.Fatal("B index", err)
	}
	times := map[string]time.Duration{"Open": end.Sub(start), "toPins": pins.Sub(start), "restore": restored.Sub(pins), "tail": end.Sub(restored), "reduce": reduce}
	loadBreakdown(t, s, a, times)
	return times
}

// A second, serial pass isolates the same interleaved operations without
// instrumentation in production. These timings exclude file IO and Open.
func loadBreakdown(t *testing.T, s *Store, rows []Row, times map[string]time.Duration) {
	x := &Store{match: s.match, offsets: make(map[int64]location), dedupe: make(map[identity]location), rows: make(map[string][]Row)}
	log := readFile(t, s.dir, "rules.jsonl")
	for i, row := range rows {
		b, rest, ok := bytes.Cut(log, []byte{'\n'})
		if !ok || row != (Row{Offset: x.head.end, Seq: int64(i + 1), Events: int64(i + 1)}) {
			t.Fatal("wrong row", i)
		}
		log = rest
		start := loadNow()
		d, r, err := decode(b)
		if err != nil || (i == 0 && d.Prev != nil) || (i > 0 && (d.Prev == nil || *d.Prev != x.head.digest)) {
			t.Fatal("line verification", i)
		}
		decoded := loadNow()
		if err := x.validate(r); err != nil {
			t.Fatal("record validation", i, err)
		}
		validated := loadNow()
		if _, err := x.prior(r.Request, d.RequestDigest); err != nil {
			t.Fatal(err)
		}
		x.index(r, d.RequestDigest, b)
		times["serialIndexes"] += loadNow().Sub(validated)
		times["serialDecode"] += decoded.Sub(start)
		times["serialValidate"] += validated.Sub(decoded)
		if x.head != s.offsets[row.Offset] || x.head != s.dedupe[identity{"A", r.Request.CommandID}] {
			t.Fatal("wrong offset or dedupe digest", i)
		}
	}
	if len(log) != 0 || x.head != s.head {
		t.Fatal("wrong head")
	}
}
