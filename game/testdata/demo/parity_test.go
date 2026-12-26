package demo

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	demo "bge.invalid/engine/examples/demo/testdata/original"
	"bge.invalid/engine/game"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/unstable/storage"
	"bge.invalid/engine/wire"
)

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func canonical(t *testing.T, value any) []byte {
	t.Helper()
	b, err := wire.Canonical(value)
	requireOK(t, err)
	return b
}

func same(t *testing.T, a, b any) {
	t.Helper()
	x, y := canonical(t, a), canonical(t, b)
	if !bytes.Equal(x, y) {
		t.Fatalf("got %s, want %s", x, y)
	}
}

type vectors map[string][]byte

func packets(t *testing.T) vectors {
	raw, err := os.ReadFile("../../contracts/v1/vectors.json")
	requireOK(t, err)
	var rows []struct{ Name, Input string }
	requireOK(t, json.Unmarshal(raw, &rows))
	v := vectors{}
	for _, r := range rows {
		v[r.Name] = []byte(r.Input)
	}
	return v
}

func (v vectors) request(t *testing.T, name string) wire.Request {
	t.Helper()
	r, err := wire.DecodeRequest(v[name])
	requireOK(t, err)
	return r
}

func (v vectors) reply(t *testing.T, name string) wire.Response {
	t.Helper()
	r, err := wire.DecodeResponse(v[name])
	requireOK(t, err)
	return r
}

func factory(t *testing.T) game.Factory {
	t.Helper()
	reg := Game()
	f, err := reg.Load("")
	requireOK(t, err)
	original := demo.Game()
	ref := demo.Factory()
	same(t, reg.Books, original.Books)
	same(t, reg.GateSetups, original.GateSetups)
	if reg.ID != original.ID || f.Versions != ref.Versions || f.Privacy != ref.Privacy || f.Open == nil {
		t.Fatal("different registration")
	}
	return f
}

func open(t *testing.T, f game.Factory, r wire.Request) exec.Engine {
	t.Helper()
	e, err := f.Open(r.Match, *r.Config, [32]byte{})
	requireOK(t, err)
	return e
}

func checkpoint(t *testing.T, e exec.Engine) []byte {
	t.Helper()
	raw, err := e.Checkpoint()
	requireOK(t, err)
	return raw
}

type trace struct {
	replies []wire.Response
	steps   []*exec.Step
	durable []bool
	exits   []int
	journal []byte
}

func (x trace) equal(t *testing.T, y trace) bool {
	t.Helper()
	return bytes.Equal(canonical(t, x.replies), canonical(t, y.replies)) &&
		bytes.Equal(canonical(t, x.steps), canonical(t, y.steps)) &&
		bytes.Equal(canonical(t, x.durable), canonical(t, y.durable)) &&
		bytes.Equal(canonical(t, x.exits), canonical(t, y.exits)) && bytes.Equal(x.journal, y.journal)
}

// Exercise the real journal, including durable denials. Restart from disk
// after each success so the retry is served by recovered storage.
func record(t *testing.T, f game.Factory, tape []wire.Request) trace {
	t.Helper()
	var x trace
	dir := t.TempDir()
	create := tape[0]
	e := open(t, f, create)
	start := func() *storage.Store {
		s, err := storage.Open(dir, create.Match, storage.Recovery{
			CheckPins: func(p storage.Pins) error {
				if p != storage.Pins(e.Pins()) {
					return storage.ErrPinned
				}
				return nil
			},
			Replay: func(r storage.Record) error {
				return e.Replay(r.Request, r.Result, (*exec.Step)(r.Step))
			},
		})
		requireOK(t, err)
		return s
	}
	store := start()
	defer func() { requireOK(t, store.Close()) }()
	for _, r := range tape {
		var out exec.Outcome
		if r.IsWrite() {
			cached, hit, err := store.Lookup(r)
			requireOK(t, err)
			if hit {
				out.Result = cached
			}
		}
		if !out.Result.Replayed {
			out = e.Prepare(r, nil)
		}
		x.replies = append(x.replies, out.Result)
		x.exits = append(x.exits, out.Result.ExitCode())
		x.steps = append(x.steps, out.Step)
		x.durable = append(x.durable, out.Durable)
		if out.Durable {
			rec := storage.Record{Request: r, Result: out.Result, Step: (*storage.Step)(out.Step)}
			if r.Cmd == "new" {
				rec.Genesis = &storage.Genesis{Pins: storage.Pins(e.Pins())}
			}
			requireOK(t, store.Append(rec))
		}
		if out.Step == nil {
			if out.Publish != nil {
				t.Fatal("effect without a step")
			}
			continue
		}
		if !out.Durable || out.Publish == nil {
			t.Fatal("unlogged step")
		}
		requireOK(t, out.Publish())
		if out.Publish() == nil {
			t.Fatal("published twice")
		}
		want := checkpoint(t, e)
		restored := open(t, f, create)
		requireOK(t, restored.Restore(want, *out.Step))
		requireOK(t, store.Close())
		e = open(t, f, create)
		store = start()
		for _, candidate := range []exec.Engine{e, restored} {
			if !bytes.Equal(checkpoint(t, candidate), want) {
				t.Fatal("restart changed checkpoint")
			}
		}
	}
	var err error
	x.journal, err = os.ReadFile(filepath.Join(dir, "rules.jsonl"))
	requireOK(t, err)
	return x
}

func compare(t *testing.T, tape ...wire.Request) trace {
	t.Helper()
	ref := record(t, demo.Factory(), tape)
	got := record(t, factory(t), tape)
	if !got.equal(t, ref) {
		t.Fatal("DEMO responses, steps, durability, exits or rules.jsonl differ")
	}
	return got
}

func TestDemoSequence(t *testing.T) {
	v := packets(t)
	commit := v.request(t, "commit")
	stale := commit
	stale.CommandID = "demo_finish_0002"
	x := compare(t, v.request(t, "new"), v.request(t, "view"), v.request(t, "expand"), v.request(t, "preview"), commit, commit, stale)
	same(t, x.exits, []int{0, 0, 0, 0, 0, 0, 3})
	same(t, x.durable, []bool{true, false, false, false, true, false, false})
	if x.steps[0] == nil || x.steps[4] == nil || bytes.Count(x.journal, []byte{'\n'}) != 2 {
		t.Fatal("missing successful write")
	}
	for i, name := range []string{"view-reply", "expand-reply", "preview-reply", "commit-reply", "commit-reply", "stale-basis"} {
		want := v.reply(t, name)
		want.Replayed = i == 4
		same(t, x.replies[i+1], want)
	}
	t.Logf("DEMO finished at revision %d with %d journal bytes", x.replies[4].Rev, len(x.journal))
	// Prove that a difference confined to each byte stream is detected.
	y := x
	y.journal = x.journal[1:]
	if y.equal(t, x) {
		t.Fatal("missed journal drift")
	}
	y = x
	y.steps = append([]*exec.Step(nil), x.steps...)
	y.steps[4] = x.steps[0]
	if y.equal(t, x) {
		t.Fatal("missed step drift")
	}
	y = x
	y.replies = append([]wire.Response(nil), x.replies...)
	y.replies[5].Replayed = false
	if y.equal(t, x) {
		t.Fatal("missed retry drift")
	}
}

func TestDemoDenialsAndLog(t *testing.T) {
	v := packets(t)
	create := v.request(t, "new")
	bad := v.request(t, "new")
	bad.Config.Scenario = "unsupported"
	x := compare(t, bad)
	if x.replies[0].Reject.Code != "INVALID_CONFIG" || x.steps[0] != nil {
		t.Fatal("invalid config")
	}
	extra := v.request(t, "commit")
	extra.CommandID = "extra_step_00001"
	extra.Action.Path = append(extra.Action.Path, wire.Step{Name: "extra", IDs: []string{"finish"}})
	cursor := "next"
	page := v.request(t, "expand")
	page.Cursor = &cursor
	prefix := v.request(t, "expand")
	prefix.Path = v.request(t, "commit").Action.Path
	x = compare(t, create, page, prefix, extra, extra, v.request(t, "view"), v.request(t, "commit"), v.request(t, "log"), v.request(t, "wait"))
	for i, code := range []string{"BAD_CURSOR", "ILLEGAL_PREFIX", "ILLEGAL_ACTION", "ILLEGAL_ACTION"} {
		if r := x.replies[i+1].Reject; r == nil || r.Code != code || x.steps[i+1] != nil {
			t.Fatal("bad rejection", i, r)
		}
	}
	if !x.durable[3] || !x.replies[4].Replayed || bytes.Count(x.journal, []byte{'\n'}) != 3 {
		t.Fatal("wrong denial persistence")
	}
	same(t, x.replies[3].Reject.RuleRef, wire.Refs{rule})
	same(t, x.replies[5], v.reply(t, "view-reply"))
	same(t, x.replies[6], v.reply(t, "commit-reply"))
	same(t, x.replies[7].Data, wire.LogData{After: 2, Events: x.replies[6].Data.(wire.WriteData).Events})
}

func TestDemoRecovery(t *testing.T) {
	v := packets(t)
	create, commit := v.request(t, "new"), v.request(t, "commit")
	original := record(t, demo.Factory(), []wire.Request{create, commit})
	for _, f := range []game.Factory{demo.Factory(), factory(t)} {
		e := open(t, f, create)
		requireOK(t, e.Replay(create, original.replies[0], original.steps[0]))
		before := checkpoint(t, e)
		same(t, e.Prepare(v.request(t, "preview"), nil).Result, v.reply(t, "preview-reply"))
		last := e.Prepare(commit, nil)
		same(t, last.Step, original.steps[1])
		broken := *last.Step
		broken.Facts = bytes.Replace(broken.Facts, []byte(`"body":{}`), []byte(`"body":{"extra":true}`), 1)
		if bytes.Equal(broken.Facts, last.Step.Facts) || e.Replay(commit, last.Result, &broken) == nil {
			t.Fatal("replayed a damaged fact")
		}
		if !bytes.Equal(checkpoint(t, e), before) {
			t.Fatal("preview, unpublished write or damaged replay had an effect")
		}
		same(t, e.Prepare(v.request(t, "view"), nil).Result, v.reply(t, "view-reply"))
		restored := open(t, f, create)
		requireOK(t, restored.Restore(before, *original.steps[0]))
		alt := commit
		alt.CommandID = "after_recovery_01"
		repeated := restored.Prepare(alt, nil)
		want := v.reply(t, "commit-reply")
		want.Receipt.CommandID = alt.CommandID
		same(t, repeated.Result, want)
		same(t, repeated.Step, last.Step)
		requireOK(t, repeated.Publish())
		terminal := open(t, f, create)
		requireOK(t, terminal.Restore(checkpoint(t, restored), *repeated.Step))
		for _, end := range []exec.Engine{restored, terminal} {
			same(t, end.Prepare(commit, nil).Result, v.reply(t, "stale-basis"))
			same(t, end.Prepare(v.request(t, "log"), nil).Result.Data, wire.LogData{After: 2, Events: want.Data.(wire.WriteData).Events})
		}
	}
}
