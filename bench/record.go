package bench

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"bge.invalid/engine/bench/phase"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/table"
)

// Write diagnostics after LF, outside both process and handler timers.
func saveTimes() {
	if os.Getenv("BGE_BENCH_TIMES") == "1" {
		b, err := json.Marshal(phase.Times)
		check(err)
		check(os.WriteFile("times.json", b, 0600))
	}
}

const recordHeader = "title,depth,op,path,round,seq,ns,service,prepare,appendOther,write,flush,invalidate,publish,checkpoint,cacheFlush,markerRead,markerSave,recover,read,pid,clientPID"

type recorder struct {
	*csv.Writer
	title string
}

func (w recorder) row(depth int, op, path string, round, seq int, s sample, t phase.CommitTimes) {
	other := t.Append - t.Write - t.Flush - t.Invalidate
	require(other >= 0 && s.NS > 0 && (path != "persistent" && path != "warm-cli" || s.Service > 0), "invalid times")
	if op == "commit" {
		require(t.Syncs == 1 && t.Prepare > 0 && t.Append > 0, "missing commit overlay or flush")
		require((seq%32 == 0) == (t.Saves == 1) && (seq%32 == 0) == (t.Checkpoint > 0), "unexpected periodic checkpoint")
	}
	row := []string{w.title, strconv.Itoa(depth), op, path, strconv.Itoa(round), strconv.Itoa(seq)}
	for _, n := range []int64{s.NS, s.Service, t.Prepare, other, t.Write, t.Flush, t.Invalidate, t.Publish, t.Checkpoint, t.CacheFlush, t.MarkerRead, t.MarkerSave, t.Recover, t.Read, int64(s.PID), int64(s.ClientPID)} {
		row = append(row, strconv.FormatInt(n, 10))
	}
	check(w.Write(row))
	w.Flush()
	check(w.Error())
}

func (a Series) record(cat Catalog, r Recipe, title, kind string) {
	require(a.Out != "" && r.Next != nil && a.N > 0, "need output, title and count")
	f := inspect(a.Fixture)
	require(f.depth == 5000, "expected 5000 decisions")
	fmt.Println(title, kind, f.journal)
	check(os.MkdirAll(a.Out, 0700))
	file, err := os.OpenFile(filepath.Join(a.Out, title+"-"+kind+".csv"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	check(err)
	defer file.Close()
	w := recorder{csv.NewWriter(file), title}
	check(w.Write(strings.Split(recordHeader, ",")))
	switch kind {
	case "stream":
		for _, d := range []int{0, f.depth} {
			w.stream(cat, r, f, d, a.N)
		}
	case "matrix", "absent":
		require(kind != "absent" || a.N == 1, "exactly one absent trial")
		w.matrix(cat, f, a.N, kind == "absent")
	default:
		panic("unknown sample set")
	}
}

func (w recorder) matrix(cat Catalog, f fixture, n int, absent bool) {
	exe, err := os.Executable()
	check(err)
	check(os.Setenv("BGE_BENCH_TIMES", "1"))
	defer os.Unsetenv("BGE_BENCH_TIMES")
	tmp, err := os.MkdirTemp("", "matrix-")
	check(err)
	defer os.RemoveAll(tmp)
	store := f.clone(tmp, !absent)
	q, err := wire.DecodeRequest(read(filepath.Join(f.root, "commit.json")))
	check(err)
	jobs := operations(q, Recipe{})
	log := filepath.Join(store, filepath.Base(f.match), "rules.jsonl")
	var prime []byte
	// Earn a real clean marker and advance the frozen one-record tail.
	warmup := func() {
		s, e := host.Open(ctx, store, cat()...)
		check(e)
		v := jobs[0].Request
		reply := grant(s, v)(ctx, v)
		success(v, reply)
		b, e := wire.Canonical(reply)
		check(e)
		if prime == nil {
			prime = append(b, '\n')
		}
		equal(prime, append(b, '\n'))
		check(s.Close())
	}
	if !absent {
		warmup()
	}
	var written string
	for _, j := range jobs {
		modes := []string{"persistent", "warm-cli", "cached"}
		if absent {
			if !j.Request.IsWrite() {
				continue
			}
			modes = []string{"absent"}
		}
		var ref []byte
		for i := range n {
			for _, mode := range modes {
				s := measure(f, tmp, store, exe, mode, j.Request, !absent)
				if ref == nil {
					ref = s.Reply
				}
				equal(ref, s.Reply)
				if mode == "persistent" || mode == "warm-cli" {
					equal(prime, s.Prime)
				}
				var times phase.CommitTimes
				p := filepath.Join(tmp, "times.json")
				check(json.Unmarshal(read(p), &times))
				check(os.Remove(p))
				seq := f.depth + 1
				if j.Request.IsWrite() {
					seq++
					sum := hash(log)
					if written == "" {
						written = sum
					}
					require(written == sum && sum != f.journal, "journal drift")
					if !absent {
						f.rewind(tmp, store, true)
						f.resetDerived(store, true)
						warmup()
					}
				}
				w.row(f.depth, j.Name, mode, i+1, seq, s, times)
			}
		}
		fmt.Printf("%s %s reply=%x\n", w.title, j.Name, sha256.Sum256(ref))
	}
}

func (w recorder) stream(cat Catalog, r Recipe, f fixture, d, n int) {
	tmp, err := os.MkdirTemp("", "stream-")
	check(err)
	defer os.RemoveAll(tmp)
	store := filepath.Join(tmp, "store")
	var q wire.Request
	if d > 0 {
		store = f.clone(tmp, r.Rebuild == 0)
		q, err = wire.DecodeRequest(read(filepath.Join(f.root, "commit.json")))
		check(err)
		if r.Rebuild > 0 {
			// Trim a non-repeating suffix only on the disposable copy.
			p := filepath.Join(store, filepath.Base(f.match), "rules.jsonl")
			b := read(p)
			for range r.Rebuild {
				b = b[:bytes.LastIndexByte(b[:len(b)-1], '\n')+1]
			}
			require(bytes.Count(b, []byte{'\n'}) == d+1-r.Rebuild, "bad restart")
			check(os.Truncate(p, int64(len(b))))
		}
	}
	s, err := host.Open(ctx, store, cat()...)
	check(err)
	var seed [32]byte
	for i := range seed {
		seed[i] = 1
	}
	any(s).(tagged).TestSetup(&seed, "")
	h := &History{s: s, grants: map[string]*table.Grant{}}
	if d == 0 {
		first, _, _ := bytes.Cut(read(filepath.Join(f.match, "rules.jsonl")), []byte{10})
		var genesis struct{ Request json.RawMessage }
		check(json.Unmarshal(first, &genesis))
		create, err := wire.DecodeRequest(genesis.Request)
		check(err)
		h.Submit(create)
	} else {
		h.seq = d + 1 - r.Rebuild
		h.match = q.Match
		for i := d - r.Rebuild; i < d; i++ {
			h.Submit(r.Next(h, i))
		}
	}
	require(h.seq == d+1, "wrong stream depth")
	check(s.Close())
	phase.Times = phase.CommitTimes{}
	h.s, err = host.Open(ctx, store, cat()...)
	check(err)
	h.grants = map[string]*table.Grant{}
	for i := range n {
		q := r.Next(h, d+i)
		phase.Times.Read = 0
		handler := h.s.Handler(h.grants[q.Seat])
		start := phase.Now()
		out := handler(ctx, q)
		success(q, out)
		b, e := wire.Canonical(out)
		packet := append(b, '\n')
		ns := phase.Now() - start
		check(e)
		require(len(packet) > 1, "empty reply")
		h.seq++
		if i == n-1 {
			check(h.s.Close())
		}
		w.row(d, "commit", "stream", i+1, h.seq, sample{NS: ns, Service: ns, PID: os.Getpid()}, phase.Times)
		phase.Times = phase.CommitTimes{}
	}
	require(inspect(tmp).depth == d+n, "stream length")
}
