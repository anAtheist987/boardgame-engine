package bench

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/table"
)

// Time Server.Close separately from the LF. At creation compare the same
// marker hit with and without an explicit head. At seq 32 the periodic
// save has already run. The frozen 5000-decision input has a one-step tail.
func (a Series) shutdown(cat Catalog, r Recipe, title string) {
	f := inspect(a.Fixture)
	require(f.depth == 5000 && a.N > 0 && r.Play != nil, "need depth fixture and recipe")
	for _, depth := range []int{0, 31, 5000} {
		m := closeSamples{values: map[string][]int64{}, replies: map[string][]byte{}}
		for i := range a.N {
			m.trial(cat, r, f, a.RAM, a.Deep, depth, i)
		}
		for _, key := range []string{"close", "restore", "replay", "current", "after-commit", "view", "expand", "preview", "commit", "service"} {
			if x := m.values[key]; len(x) != 0 {
				fmt.Printf("%s seq=%d %s n=%d median/max %.3f/%.3f ms\n", title, depth+1, key, len(x), float64(Quantile(x, 50))/1e6, float64(Quantile(x, 100))/1e6)
			}
		}
	}
}

type closeSamples struct {
	values  map[string][]int64
	replies map[string][]byte
	written string
}

func (m *closeSamples) record(name string, ns int64) { m.values[name] = append(m.values[name], ns) }

func (m *closeSamples) closeTime(s *host.Server, name string) {
	start := time.Now()
	check(s.Close())
	m.record(name, time.Since(start).Nanoseconds())
}

func (m *closeSamples) verify(key string, b []byte) {
	if m.replies[key] == nil {
		m.replies[key] = b
	}
	equal(m.replies[key], b)
}

func (m *closeSamples) trial(cat Catalog, r Recipe, f fixture, ram, deep bool, depth, i int) {
	parent := ""
	if ram {
		parent = "/dev/shm"
	}
	tmp, e := os.MkdirTemp(parent, "shutdown-")
	check(e)
	defer os.RemoveAll(tmp)
	store := filepath.Join(tmp, "store")
	open := func() *host.Server {
		s, err := host.Open(ctx, store, cat()...)
		check(err)
		return s
	}
	var q wire.Request
	if depth < 5000 {
		s := open()
		var seed [32]byte
		for k := range seed {
			seed[k] = 1
		}
		any(s).(tagged).TestSetup(&seed, "")
		h := &History{s: s, grants: map[string]*table.Grant{}}
		q = r.Play(h, depth)
		require(h.seq == depth+1, "depth")
		m.closeTime(s, "close")
	} else {
		_, mem := f.copyStore(tmp, true, ram)
		if mem != nil {
			defer mem.Close()
		}
		q, e = wire.DecodeRequest(read(filepath.Join(f.root, "commit.json")))
		check(e)
		s := open()
		v := operations(q, Recipe{})[0].Request
		success(v, grant(s, v)(ctx, v))
		m.closeTime(s, "close")
	}
	match := inspect(tmp).match
	cp := filepath.Join(match, "checkpoint.json")
	idx := filepath.Join(match, "rules.idx")
	log := filepath.Join(match, "rules.jsonl")
	for _, file := range []string{cp, idx} {
		st, err := os.Stat(file)
		if depth == 0 {
			require(os.IsNotExist(err), "unexpected creation cache")
		} else {
			require(err == nil && st.Size() > 0, "missing head")
		}
	}
	if deep && depth != 31 {
		m.calls(tmp, store, log, depth, i, q)
		return
	}
	v := operations(q, Recipe{})[0].Request
	if depth == 0 {
		// Arrange both generations outside the timer. Alternate
		// order to avoid always giving one side the second open.
		s := open()
		success(v, grant(s, v)(ctx, v))
		check(any(s).(tagged).TestCheckpoint(q.Match))
		check(s.Close())
		snap, prefix := read(cp), read(idx)
		for j := range 2 {
			key := "restore"
			if (i+j)%2 == 0 {
				check(os.WriteFile(cp, snap, 0600))
				check(os.WriteFile(idx, prefix, 0600))
			} else {
				key = "replay"
				check(os.Remove(cp))
				check(os.Remove(idx))
			}
			start := time.Now()
			s := open()
			resp := grant(s, v)(ctx, v)
			m.record(key, time.Since(start).Nanoseconds())
			success(v, resp)
			raw, err := wire.Canonical(resp)
			check(err)
			m.verify("view", raw)
			check(s.Close())
		}
		return
	}
	s := open()
	success(v, grant(s, v)(ctx, v))
	m.closeTime(s, "current")
	s = open()
	success(q, grant(s, q)(ctx, q))
	m.closeTime(s, "after-commit")
	var head struct{ Offset int64 }
	st, err := os.Stat(log)
	check(err)
	check(json.Unmarshal(read(cp), &head))
	require(head.Offset == st.Size(), "stale head")
}

// Alternate fresh copies for the two commit paths. Reads precede the
// cold commit and share the same verified, unchanged head.
func (m *closeSamples) calls(tmp, store, log string, depth, i int, q wire.Request) {
	exe, err := os.Executable()
	check(err)
	run := func(mode string, j Job) {
		x := launch(exe, tmp, mode, store, "", j.Request)
		report := filepath.Join(tmp, "bge-cache-report.json")
		var o observation
		check(json.Unmarshal(read(report), &o))
		check(os.Remove(report))
		write := j.Request.IsWrite()
		if depth != 0 {
			require(o.clean(write, depth), "missing verified head")
		} else {
			require(o == (observation{FullLines: 1, Replayed: 1, AppendSyncs: map[bool]int{true: 1}[write]}), "expected clean creation replay")
		}
		m.verify(j.Name, x.Reply)
		if write {
			sum := hash(log)
			if m.written == "" {
				m.written = sum
			}
			require(sum == m.written, "journal drift")
		}
		if mode == "persistent" {
			m.record("service", x.Service)
		} else {
			m.record(j.Name, x.NS)
		}
	}
	if i%2 == 1 {
		run("persistent", Job{"commit", q})
	} else {
		for _, j := range operations(q, Recipe{}) {
			run("cold", j)
		}
	}
}
