// Package bench measures successful v1 calls on disposable, seeded journals.
// The tagged host is required to build fixtures, never a player's store.
package bench

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"time"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
)

type Catalog func() []exec.Factory

// Recipe returns the next unsubmitted commit. Heavy optionally selects a
// named, non-root expansion at that frontier.
type Recipe struct {
	Play func(*History, int) wire.Request
	// Next chooses a repeatable continuation after i decisions for a
	// diagnostic stream. Rebuild replaces a non-repeatable suffix.
	Next    func(*History, int) wire.Request
	Rebuild int
	Heavy   string
	Prefix  wire.Path
}
type Registry map[string]Recipe

func Demo(h *History, n int) wire.Request {
	match := "single"
	if n > 0 {
		match = "composed_DEMO"
	} // requires the lab-only episode overlay
	h.Submit(wire.Request{V: 1, Cmd: "new", Game: "DEMO", Seat: "A", Match: match, Config: &wire.Config{Scenario: "single", Seats: []string{"A"}, Variants: wire.Fields{}}})
	for i := 0; ; i++ {
		q := h.Choice("A", "", wire.Action{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}})
		if i == n {
			return q
		}
		h.Submit(q)
	}
}

type tagged interface {
	TestSetup(*[32]byte, string)
	TestCheckpoint(string) error
}

type History struct {
	direct    func(wire.Request) wire.Response
	s         *host.Server
	grants    map[string]*table.Grant
	match     string
	seq, save int
	profile   bool
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
func require(ok bool, reason string) {
	if !ok {
		panic(reason)
	}
}

var ctx = context.Background()

func grant(s *host.Server, q wire.Request) transport.Handler {
	g, code := s.Grant(table.Binding{Match: q.Match, Seat: q.Seat, Role: table.Principal, Create: q.Cmd == "new"}, time.Hour)
	require(code == "", "grant failed "+code)
	return s.Handler(g)
}
func success(q wire.Request, r wire.Response) {
	if !r.OK && r.Reject != nil {
		panic(q.Cmd + " rejected " + r.Reject.Code)
	}
	require(r.OK && !r.Replayed && transport.Matches(q, r), "invalid or replayed reply")
	if q.IsWrite() {
		require(r.Receipt != nil && r.Receipt.CommandID == q.CommandID && r.Receipt.Rev == r.Rev, "missing receipt")
	}
}
func (h *History) call(q wire.Request) wire.Response {
	if h.direct != nil {
		r := h.direct(q)
		success(q, r)
		return r
	}
	g := h.grants[q.Seat]
	if g == nil {
		var code string
		g, code = h.s.Grant(table.Binding{Match: q.Match, Seat: q.Seat, Role: table.Principal, Create: q.Cmd == "new"}, time.Hour)
		require(code == "", "grant "+code)
		h.grants[q.Seat] = g
	}
	r := h.s.Handler(g)(ctx, q)
	success(q, r)
	// Revision is seat-local. Only the count of confirmed writes measures depth.
	return r
}

// Frontier runs a recipe in memory for allocation tests. Publish each
// successful setup decision once, leaving the measured commit unsubmitted.
func Frontier(cat Catalog, recipe Recipe, depth int) (exec.Engine, wire.Request) {
	var engine exec.Engine
	h := &History{direct: func(q wire.Request) wire.Response {
		if q.Cmd == "new" {
			var seed [32]byte
			for i := range seed {
				seed[i] = 1
			}
			for _, f := range cat() {
				if f.Versions.Game == q.Game {
					var err error
					engine, err = f.Open(q.Match, *q.Config, seed)
					check(err)
					break
				}
			}
			require(engine != nil, "missing factory")
		}
		o := engine.Prepare(q, nil)
		success(q, o.Result)
		require(o.Durable == q.IsWrite() && (o.Publish != nil) == q.IsWrite(), "wrong publication")
		if o.Publish != nil {
			check(o.Publish())
		}
		return o.Result
	}}
	q := recipe.Play(h, depth)
	require(h.seq == depth+1 && q.Match == h.match && q.Cmd == "commit", "wrong frontier")
	return engine, q
}
func (h *History) Submit(q wire.Request) {
	if h.seq == 0 {
		require(q.Cmd == "new", "missing new")
		h.match = q.Match
	} else {
		require(q.Cmd == "commit" && q.Match == h.match, "expected forward decision")
	}
	h.seq++
	q.CommandID = fmt.Sprintf("bench_step_%08d", h.seq)
	if h.profile && h.seq > 4501 {
		pprof.Do(ctx, pprof.Labels("phase", "commit"), func(context.Context) { h.call(q) })
	} else {
		h.call(q)
	}
	if h.seq == h.save && h.seq%32 != 0 {
		check(any(h.s).(tagged).TestCheckpoint(h.match))
	}
	if h.seq%500 == 0 {
		fmt.Fprintln(os.Stderr, "confirmed", h.seq)
	}
}

// Choice resolves live prompt versions. A rule suffix disambiguates parallel
// windows. A blank suffix selects a matching action via the root menu.
func (h *History) Choice(seat, ref string, a wire.Action) wire.Request {
	q := wire.Request{V: 1, Match: h.match, Seat: seat, Cmd: "view"}
	prompts := h.call(q).Data.(wire.ViewData).View.Prompts
	for _, p := range prompts {
		require(p.Seat == seat, "foreign prompt")
		ok := ref == ""
		for _, r := range p.RuleRef {
			ok = ok || strings.HasSuffix(r, "#"+ref)
		}
		if !ok {
			continue
		}
		q.Basis = fmt.Sprintf("%s@%d", p.ID, p.Ver)
		if (len(prompts) > 1 && ref == "") || a.Path == nil {
			q.Cmd = "expand"
			q.Path = wire.Path{}
			found := false
			for _, o := range h.call(q).Data.(wire.ExpandData).Node.Options {
				if len(o.Path) > 0 && len(o.Path[0].IDs) == 1 && o.Path[0].IDs[0] == a.Kind && (a.Path != nil || o.Leaf) {
					if a.Path == nil {
						a.Path = o.Path
					}
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		q.Cmd = "commit"
		q.Action = &a
		q.Path = nil
		q.CommandID = fmt.Sprintf("bench_step_%08d", h.seq+1)
		return q
	}
	panic(fmt.Sprintf("no live choice at %d", h.seq))
}

type Job struct {
	Name    string
	Request wire.Request
}

func operations(q wire.Request, r Recipe) []Job {
	v := wire.Request{V: 1, Cmd: "view", Match: q.Match, Seat: q.Seat}
	e := v
	e.Cmd = "expand"
	e.Basis = q.Basis
	e.Path = wire.Path{}
	p := q
	p.Cmd = "preview"
	p.CommandID = ""
	jobs := []Job{{"view", v}, {"expand", e}, {"preview", p}, {"commit", q}}
	if r.Heavy != "" {
		e.Path = r.Prefix
		jobs = append(jobs, Job{r.Heavy, e})
	}
	return jobs
}
func prepare(dir string, cat Catalog, r Recipe, n int, head bool) {
	buildHistory(dir, cat, r, n, head, "", "")
}

func buildHistory(dir string, cat Catalog, r Recipe, n int, head bool, profile, match string) {
	check(os.Mkdir(dir, 0700))
	if profile != "" {
		require(n == 5000 && match != "", "profile needs depth 5000 and match")
		m := filepath.Join(dir, "store", fmt.Sprintf("match-%x", sha256.Sum256([]byte(match))))
		check(os.MkdirAll(m, 0700))
		defer ramJournal(filepath.Join(m, "rules.jsonl")).Close()
	}
	s, err := host.Open(ctx, filepath.Join(dir, "store"), cat()...)
	check(err)
	t, ok := any(s).(tagged)
	require(ok, "build with -tags bge_test")
	var seed [32]byte
	for i := range seed {
		seed[i] = 1
	}
	t.TestSetup(&seed, "")
	h := &History{s: s, grants: map[string]*table.Grant{}, save: max(1, n)}
	if profile != "" {
		h.profile = true
		f, err := os.Create(profile)
		check(err)
		defer f.Close()
		check(pprof.StartCPUProfile(f))
		defer pprof.StopCPUProfile()
	}
	if head {
		h.save = n + 1
	}
	q := r.Play(h, n)
	require(!h.profile || match == q.Match, "wrong profile match")
	require(h.seq == n+1 && q.Match == h.match && q.Cmd == "commit", "wrong depth or successor")
	// Preserve the requested measurement frontier across a production
	// shutdown, which may advance both caches to the head.
	type artifact struct {
		path string
		data []byte
	}
	var saved []artifact
	if h.save < h.seq && h.seq%32 != 0 {
		m := filepath.Join(dir, "store", fmt.Sprintf("match-%x", sha256.Sum256([]byte(h.match))))
		for _, name := range []string{"checkpoint.json", "rules.idx"} {
			p := filepath.Join(m, name)
			saved = append(saved, artifact{p, read(p)})
		}
	}
	check(s.Close())
	for _, file := range saved {
		check(os.WriteFile(file.path, file.data, 0600))
	}
	for _, j := range operations(q, r) {
		b, err := wire.Canonical(j.Request)
		check(err)
		_, err = wire.DecodeRequest(b)
		check(err)
		check(os.WriteFile(filepath.Join(dir, j.Name+".json"), b, 0600))
	}
}
