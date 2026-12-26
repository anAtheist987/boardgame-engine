package bench

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

// Quantile implements nearest rank on non-empty, unpooled samples.
func Quantile(x []int64, p int) int64 {
	require(p > 0 && p <= 100 && len(x) > 0, "invalid percentile")
	y := slices.Clone(x)
	slices.Sort(y)
	return y[(len(x)*p-1)/100]
}
func read(p string) []byte { b, e := os.ReadFile(p); check(e); return b }
func hash(path string) string {
	f, e := os.Open(path)
	check(e)
	h := sha256.New()
	_, e = io.Copy(h, f)
	check(e)
	check(f.Close())
	return fmt.Sprintf("%x", h.Sum(nil))
}

type fixture struct {
	root, match, journal string
	depth                int
}

func inspect(root string) fixture {
	paths, e := filepath.Glob(filepath.Join(root, "store", "match-*", "rules.jsonl"))
	check(e)
	require(len(paths) == 1, "need exactly one journal")
	data := read(paths[0])
	n := bytes.Count(data, []byte{'\n'})
	require(n > 0 && data[len(data)-1] == '\n', "incomplete journal")
	return fixture{root, filepath.Dir(paths[0]), fmt.Sprintf("%x", sha256.Sum256(data)), n - 1}
}

// Copy only the private measurement inputs into a fresh root. The clone
// must be durable before the timer starts, including on commit trials.
func (f fixture) clone(tmp string, cached bool) string {
	store, _ := f.copyStore(tmp, cached, false)
	return store
}
func (f fixture) copyStore(tmp string, cached, ram bool) (string, *os.File) {
	store := filepath.Join(tmp, "store")
	dst := filepath.Join(store, filepath.Base(f.match))
	check(os.MkdirAll(dst, 0700))
	var mem *os.File
	names := []string{"rules.jsonl"}
	if cached {
		names = append(names, "checkpoint.json", "rules.idx")
	}
	for _, name := range names {
		in, e := os.Open(filepath.Join(f.match, name))
		check(e)
		path := filepath.Join(dst, name)
		flags := os.O_CREATE | os.O_EXCL | os.O_WRONLY
		if ram && name == "rules.jsonl" {
			mem = ramJournal(path)
			flags = os.O_WRONLY
		}
		out, e := os.OpenFile(path, flags, 0600)
		check(e)
		_, e = io.Copy(out, in)
		check(e)
		check(in.Close())
		check(out.Sync())
		check(out.Close())
	}
	return store, mem
}

// Clean shutdown can replace either cache on any operation, even a read.
// Restore the frozen generation outside the next sample. Never copy a
// clean marker. A hit has to be earned by the actual owner of this clone.
func (f fixture) resetDerived(store string, cached bool) {
	dst := filepath.Join(store, filepath.Base(f.match))
	if err := os.Remove(filepath.Join(dst, "rules.clean")); err != nil && !os.IsNotExist(err) {
		check(err)
	}
	for _, name := range []string{"rules.idx", "checkpoint.json"} {
		p := filepath.Join(dst, name)
		if !cached {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				check(err)
			}
		} else {
			src := filepath.Join(f.match, name)
			if hash(p) != hash(src) {
				fd, e := os.OpenFile(p, os.O_WRONLY|os.O_TRUNC, 0600)
				check(e)
				_, e = fd.Write(read(src))
				check(e)
				check(fd.Sync())
				check(fd.Close())
			}
		}
	}
}

type observation struct {
	IndexHit                                                                    bool
	VerifiedPrefixSeq, RestoredSeq, Replayed, FullLines, OpenSyncs, AppendSyncs int
}

func (o observation) valid(cached, write bool, n int) bool {
	if o.IndexHit != cached || o.OpenSyncs != 1 || o.AppendSyncs != map[bool]int{true: 1}[write] {
		return false
	}
	if cached {
		return o.RestoredSeq > 0 && o.VerifiedPrefixSeq == o.RestoredSeq && o.RestoredSeq+o.Replayed == n+1 && o.FullLines == o.Replayed
	}
	return o.RestoredSeq == 0 && o.VerifiedPrefixSeq == 0 && o.FullLines == n+1 && o.Replayed == n+1
}
func (o observation) clean(write bool, n int) bool {
	return o.IndexHit && o.OpenSyncs == 0 && o.AppendSyncs == map[bool]int{true: 1}[write] && o.RestoredSeq == n+1 && o.VerifiedPrefixSeq == n+1 && o.Replayed == 0 && o.FullLines == 0
}
func measure(f fixture, tmp, store, exe, mode string, q wire.Request, clean bool) sample {
	cached := mode != "absent"
	if mode == "cached" || mode == "absent" {
		mode = "cold"
	}
	s := launch(exe, tmp, mode, store, "", q)
	var o observation
	report := filepath.Join(tmp, "bge-cache-report.json")
	check(json.Unmarshal(read(report), &o))
	check(os.Remove(report))
	if clean {
		require(cached && o.clean(q.IsWrite(), f.depth), "unverified clean close")
	} else {
		require(o.valid(cached, q.IsWrite(), f.depth), "unverified cache or sync path")
	}
	require(s.NS > 0 && len(s.Reply) > 0, "no sample")
	r, e := wire.DecodeResponse(bytes.TrimSuffix(s.Reply, []byte{'\n'}))
	check(e)
	success(q, r)
	return s
}

// Reuse only a disposable copy. Before another write restore the exact
// flushed prefix. No operation here targets the frozen source.
func (f fixture) rewind(tmp, store string, cached bool) {
	info, e := os.Stat(filepath.Join(f.match, "rules.jsonl"))
	check(e)
	p := filepath.Join(store, filepath.Base(f.match), "rules.jsonl")
	fd, e := os.OpenFile(p, os.O_WRONLY, 0)
	check(e)
	check(fd.Truncate(info.Size()))
	check(fd.Sync())
	check(fd.Close())
	require(hash(p) == f.journal, "journal changed under append")
}

type Subject struct{ Exe, Pin string }
type Series struct {
	Fixture, Out, Operation      string
	Subjects                     [2]Subject
	N, Absent                    int
	ColdOnly, AbsentOnly, Resume bool
	CleanNext, RAM, Deep         bool
	PersistentOnly               bool
}

func (a Series) Run() {
	require(a.N > 0 && a.Absent > 0 && a.Out != "" && a.Fixture != "", "need positive counts, fixture and BGE_OUT")
	check(os.MkdirAll(a.Out, 0700))
	f := inspect(a.Fixture)
	var sums [2]string
	for i, s := range a.Subjects {
		require(s.Pin != "", "both pins required")
		p, e := filepath.Abs(s.Exe)
		check(e)
		a.Subjects[i].Exe = p
		sums[i] = hash(p)
	}
	paths, e := filepath.Glob(filepath.Join(f.root, "*.json"))
	check(e)
	matched := false
	for _, path := range paths {
		op := strings.TrimSuffix(filepath.Base(path), ".json")
		if a.Operation != "" && a.Operation != op {
			continue
		}
		matched = true
		q, e := wire.DecodeRequest(read(path))
		check(e)
		modes := []string{"persistent", "warm-cli", "cached", "absent"}
		if a.PersistentOnly {
			require(!a.Deep && !a.ColdOnly && !a.AbsentOnly, "incompatible path filters")
			modes = modes[:1]
		}
		if a.Deep && q.IsWrite() {
			modes = []string{"persistent", "cached", "absent"}
		}
		if a.ColdOnly || a.Deep && !q.IsWrite() {
			modes = modes[len(modes)-2:]
		}
		if a.AbsentOnly {
			modes = modes[len(modes)-1:]
		}
		var ref, prime []byte
		var written string
		for _, mode := range modes {
			n := a.N
			if mode == "absent" {
				n = a.Absent
			}
			name := filepath.Join(a.Out, op+"-"+mode)
			fmt.Println(filepath.Base(f.root), op, mode, n)
			fields := func(side int) []string {
				return []string{filepath.Base(f.root), strconv.Itoa(f.depth), f.journal, op, []string{"base", "next"}[side], a.Subjects[side].Pin, sums[side], runtime.GOOS, runtime.GOARCH, runtime.Version(), strconv.Itoa(runtime.GOMAXPROCS(0)), hash(path), hash(filepath.Join(f.match, "checkpoint.json")), hash(filepath.Join(f.match, "rules.idx"))}
			}
			meta := [2][]string{fields(0), fields(1)}
			if _, e := os.Stat(name + ".csv"); e == nil {
				require(a.Resume && complete(name, n, mode, meta), "existing cell or mismatched resume")
				continue
			}
			parent := ""
			if a.RAM {
				parent = "/dev/shm"
			}
			tmp, e := os.MkdirTemp(parent, "perf-")
			check(e)
			defer os.RemoveAll(tmp)
			cached := mode != "absent"
			store, mem := f.copyStore(tmp, cached, a.RAM)
			runCell(name, n, mode, func(i, side int) sample {
				clean := a.CleanNext && side == 1 && cached
				exe := a.Subjects[side].Exe
				if clean {
					view := wire.Request{V: 1, Cmd: "view", Match: q.Match, Seat: q.Seat}
					warmup := measure(f, tmp, store, exe, "cached", view, false)
					if prime == nil {
						prime = warmup.Reply
					}
					equal(prime, warmup.Reply)
				}
				s := measure(f, tmp, store, exe, mode, q, clean)
				if ref == nil {
					ref = s.Reply
				}
				equal(ref, s.Reply)
				if mode == "persistent" || mode == "warm-cli" {
					if prime == nil {
						prime = s.Prime
					}
					equal(prime, s.Prime)
				}
				if q.IsWrite() {
					sum := hash(filepath.Join(store, filepath.Base(f.match), "rules.jsonl"))
					if written == "" {
						written = sum
					}
					require(sum == written && sum != f.journal, "journal drift")
					f.rewind(tmp, store, mode != "absent")
				}
				f.resetDerived(store, cached)
				return s
			}, meta)
			if mem != nil {
				check(mem.Close())
			}
			check(os.RemoveAll(tmp))
		}
	}
	require(matched, "unknown operation")
}

const header = "fixture,depth,journal_sha256,op,side,pin,exe_sha256,os,arch,go,procs,request_sha256,checkpoint_sha256,index_sha256,path,round,order,ns"

func complete(name string, n int, mode string, meta [2][]string) bool {
	rows, e := csv.NewReader(bytes.NewReader(read(name + ".csv"))).ReadAll()
	paths := []string{mode}
	if mode == "persistent" {
		paths = append(paths, "service")
	} else if mode == "warm-cli" {
		paths = append(paths, "cli-service")
	}
	if e != nil || len(rows) != 1+n*2*len(paths) || !slices.Equal(rows[0], strings.Split(header, ",")) {
		return false
	}
	for i, r := range rows[1:] {
		trial := i / len(paths)
		round, order := trial/2, trial%2
		target := append(slices.Clone(meta[(round+order)%2]), paths[i%len(paths)], strconv.Itoa(round+1), strconv.Itoa(order+1))
		ns, e := strconv.ParseInt(r[len(r)-1], 10, 64)
		if e != nil || ns <= 0 || !slices.Equal(r[:len(r)-1], target) {
			return false
		}
	}
	return true
}
func runCell(name string, n int, mode string, run func(int, int) sample, fields [2][]string) {
	// A partial CSV is never a result. Publish only complete paired cells.
	out, e := os.CreateTemp(filepath.Dir(name), filepath.Base(name)+".partial-*")
	check(e)
	defer out.Close()
	w := csv.NewWriter(out)
	check(w.Write(strings.Split(header, ",")))
	values := map[string][2][]int64{}
	for i := range n {
		for j := range 2 {
			side := (i + j) % 2
			s := run(i, side)
			record := func(key string, ns int64) {
				require(ns > 0, "empty measurement")
				pair := values[key]
				pair[side] = append(pair[side], ns)
				values[key] = pair
				check(w.Write(append(fields[side], key, strconv.Itoa(i+1), strconv.Itoa(j+1), strconv.FormatInt(ns, 10))))
			}
			record(mode, s.NS)
			if mode == "persistent" {
				record("service", s.Service)
			} else if mode == "warm-cli" {
				record("cli-service", s.Service)
			}
		}
		w.Flush()
		check(w.Error())
	}
	check(out.Close())
	check(os.Rename(out.Name(), name+".csv"))
	for _, k := range []string{mode, "service"} {
		if v, ok := values[k]; ok {
			for side, x := range v {
				fmt.Printf("%s %d n=%d %.3f/%.3f ms\n", k, side, n, float64(Quantile(x, 50))/1e6, float64(Quantile(x, 95))/1e6)
			}
		}
	}
}
