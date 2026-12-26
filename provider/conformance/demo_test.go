package conformance

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"bge.invalid/engine/examples/demo"
	k "bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/provider/remote"
	"bge.invalid/engine/wire"
)

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func canon(t testing.TB, v any) []byte {
	t.Helper()
	b, err := wire.Canonical(v)
	check(t, err)
	return b
}
func vectors(t testing.TB) func(string) wire.Request {
	b, err := os.ReadFile("../../contracts/v1/vectors.json")
	check(t, err)
	var vv []struct{ Name, Input string }
	check(t, json.Unmarshal(b, &vv))
	raw := map[string]string{}
	for _, v := range vv {
		raw[v.Name] = v.Input
	}
	return func(name string) wire.Request {
		r, err := wire.DecodeRequest([]byte(raw[name]))
		check(t, err)
		return r
	}
}
func spec(command string, args ...string) remote.Spec {
	f := demo.Factory()
	return remote.Spec{Command: command, Args: args, Versions: f.Versions, Privacy: f.Privacy}
}
func goDemo(t testing.TB) remote.Spec {
	name := filepath.Join(t.TempDir(), "demo-provider.exe")
	cmd := exec.Command("go", "build", "-o", name, "../cmd/demo-provider")
	hidden(cmd)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, b)
	}
	return spec(name)
}
func pythonDemo(t testing.TB) remote.Spec {
	for _, name := range []string{"python3", "python"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		cmd := exec.Command(path, "-I", "-c", "import sys;sys.exit(sys.version_info < (3,7))")
		hidden(cmd)
		if cmd.Run() == nil {
			return spec(path, "-I", "-B", "../examples/demo.py")
		}
	}
	t.Skip("Python 3.7+ unavailable for the second-language example")
	return remote.Spec{}
}
func factory(t testing.TB, s remote.Spec) k.Factory {
	t.Helper()
	f, close, err := remote.OpenManaged(s)
	check(t, err)
	t.Cleanup(func() {
		if err := close(); err != nil {
			t.Error(err)
		}
	})
	return f
}
func open(t testing.TB, f k.Factory, r wire.Request) k.Engine {
	t.Helper()
	e, err := f.Open(r.Match, *r.Config, [32]byte{7, 6, 5})
	check(t, err)
	return e
}
func publish(t testing.TB, o k.Outcome) {
	t.Helper()
	if !o.Result.OK || o.Step == nil || o.Publish == nil || !o.Durable {
		t.Fatalf("write failed: %v", o.Result.Reject)
	}
	check(t, o.Publish())
}
func checkpoint(t testing.TB, e k.Engine) []byte {
	b, err := e.Checkpoint()
	check(t, err)
	return b
}

// Preserve every response, the complete canonical Step and its raw byte
// fields separately, so recanonicalization cannot hide a difference.
func exercise(t *testing.T, start func() k.Factory) [][]byte {
	r := vectors(t)
	f := start()
	create, commit := r("new"), r("commit")
	var records [][]byte
	record := func(o k.Outcome) k.Outcome {
		records = append(records, canon(t, o.Result), canon(t, o.Durable), canon(t, o.Step))
		if s := o.Step; s != nil {
			records = append(records, s.Facts, s.Issued, s.Random, s.Projections, canon(t, s.Batches))
		}
		return o
	}
	for _, bad := range []wire.Config{
		{Scenario: "other", Seats: []string{"A"}},
		{Scenario: "single", Seats: []string{"A", "B"}},
		{Scenario: "single", Seats: []string{"A"}, Variants: wire.Fields{"n": int64(wire.MaxInt)}},
		{Scenario: "single", Seats: []string{"A"}, Variants: wire.Fields{"s": "a\n\\n\t<&>"}},
	} {
		cr := create
		cr.Config = &bad
		o := record(open(t, f, cr).Prepare(cr, nil))
		if o.Result.Reject == nil || o.Result.Reject.Code != "INVALID_CONFIG" {
			t.Fatal("config denial")
		}
	}
	e := open(t, f, create)
	first := record(e.Prepare(create, nil))
	publish(t, first)
	before := checkpoint(t, e)
	records = append(records, before)
	for _, name := range []string{"view", "expand", "preview", "view", "wait"} {
		o := record(e.Prepare(r(name), nil))
		if !o.Result.OK || o.Step != nil || o.Publish != nil || o.Durable {
			t.Fatal(name, o.Result.Reject)
		}
	}
	x := r("expand")
	cursor := "next"
	x.Cursor = &cursor
	record(e.Prepare(x, nil))
	x.Cursor = nil
	x.Path = commit.Action.Path
	record(e.Prepare(x, nil))
	extra := r("commit")
	extra.Action.Path = append(extra.Action.Path, wire.Step{Name: "extra", IDs: []string{"finish"}})
	denied := record(e.Prepare(extra, nil))
	if !denied.Durable || denied.Result.Reject == nil || denied.Result.Reject.Code != "ILLEGAL_ACTION" {
		t.Fatal("missing durable denial")
	}
	draft := r("draft-remove")
	draft.Match, draft.Basis = create.Match, commit.Basis
	record(e.Prepare(draft, nil))
	last := record(e.Prepare(commit, nil))
	if !bytes.Equal(before, checkpoint(t, e)) {
		t.Fatal("unpublished mutation")
	}
	broken := *last.Step
	broken.Facts = bytes.Replace(broken.Facts, []byte(`"body":{}`), []byte(`"body":{"extra":true}`), 1)
	if e.Replay(commit, last.Result, &broken) == nil {
		t.Fatal("damaged replay accepted")
	}
	record(e.Prepare(r("view"), nil))
	publish(t, last)
	if last.Publish() == nil {
		t.Fatal("second publication")
	}
	after := checkpoint(t, e)
	records = append(records, after)
	// Restart the child too. Like host/demo_test.go, model the
	// host's lookup by exact request digest before dispatch to the kernel.
	f = start()
	recovered := open(t, f, create)
	check(t, recovered.Replay(create, first.Result, first.Step))
	check(t, recovered.Replay(extra, denied.Result, nil))
	check(t, recovered.Replay(commit, last.Result, last.Step))
	saved := canon(t, last.Result)
	digest, err := wire.Digest(commit)
	check(t, err)
	dispatch := func(q wire.Request) k.Outcome {
		key, err := wire.Digest(q)
		check(t, err)
		if key != digest {
			return recovered.Prepare(q, nil)
		}
		reply, err := wire.DecodeResponse(saved)
		check(t, err)
		reply.Replayed = true
		return k.Outcome{Result: reply}
	}
	if !record(dispatch(r("commit"))).Result.Replayed {
		t.Fatal("retry")
	}
	stale := commit
	stale.CommandID = "another_finish_002"
	if record(dispatch(stale)).Result.ExitCode() != 3 {
		t.Fatal("stale")
	}
	restored := open(t, f, create)
	check(t, restored.Restore(after, *last.Step))
	initial := open(t, f, create)
	check(t, initial.Restore(before, *first.Step))
	alt := commit
	alt.CommandID = "after_recovery_01"
	again := record(initial.Prepare(alt, nil))
	publish(t, again)
	if !bytes.Equal(canon(t, again.Step), canon(t, last.Step)) {
		t.Fatal("transport ID affected step")
	}
	for _, engine := range []k.Engine{e, recovered, restored, initial} {
		record(engine.Prepare(stale, nil))
		record(engine.Prepare(r("log"), nil))
		record(engine.Prepare(r("view"), nil))
		records = append(records, checkpoint(t, engine))
	}
	undo := r("undo")
	undo.Match, undo.Basis = create.Match, "ctl.undo@2"
	*undo.To = 1
	xu := r("expand")
	xu.Basis = undo.Basis
	record(restored.Prepare(xu, nil))
	reverted := record(restored.Prepare(undo, nil))
	publish(t, reverted)
	check(t, recovered.Replay(undo, reverted.Result, reverted.Step))
	records = append(records, checkpoint(t, recovered))
	record(recovered.Prepare(r("view"), nil))
	record(recovered.Prepare(stale, nil))
	return records
}

func TestByteIdentity(t *testing.T) {
	reference := exercise(t, demo.Factory)
	for name, makeSpec := range map[string]func(testing.TB) remote.Spec{"Go": goDemo, "Python": pythonDemo} {
		t.Run(name, func(t *testing.T) {
			s := makeSpec(t)
			for run := range 2 {
				got := exercise(t, func() k.Factory { return factory(t, s) })
				if i := difference(got, reference); i >= 0 {
					t.Fatalf("fresh run %d record %d differs", run, i)
				}
			}
		})
	}
}

func TestConcurrentMatches(t *testing.T) {
	s := goDemo(t)
	for _, bad := range []func(*remote.Spec){
		func(s *remote.Spec) { s.Privacy = "uncertified" },
		func(s *remote.Spec) { s.Versions.GameBuild = "other" },
		func(s *remote.Spec) { s.Versions.Config = "match" },
	} {
		wrong := s
		bad(&wrong)
		if _, err := remote.Open(wrong); err == nil {
			t.Fatal("unverified registration")
		}
	}
	f := factory(t, s)
	r := vectors(t)
	var wg sync.WaitGroup
	for i := range 6 {
		cr, c := r("new"), r("commit")
		cr.Match = string(rune('a' + i))
		c.Match = cr.Match
		e := open(t, f, cr)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, q := range []wire.Request{cr, c} {
				o := e.Prepare(q, nil)
				if !o.Result.OK || o.Publish() != nil {
					t.Error("crossed matches")
					return
				}
			}
		}()
	}
	wg.Wait()
}

func BenchmarkExpand(b *testing.B) {
	for _, name := range []string{"local", "stdio"} {
		b.Run(name, func(b *testing.B) {
			f := demo.Factory()
			if name == "stdio" {
				f = factory(b, goDemo(b))
			}
			r := vectors(b)
			e := open(b, f, r("new"))
			publish(b, e.Prepare(r("new"), nil))
			q := r("expand")
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if !e.Prepare(q, nil).Result.OK {
					b.Fatal("expand")
				}
			}
		})
	}
}
