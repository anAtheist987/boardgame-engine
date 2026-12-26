package host_test

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/wire"
)

// White-box replay and checkpoint assertions belong on the host side.
func checkWire(t *testing.T, got, want any) {
	t.Helper()
	a, err := wire.Canonical(got)
	if err != nil {
		t.Fatal(err)
	}
	b, err := wire.Canonical(want)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatalf("got %s, want %s (%v)", a, b, err)
	}
}

func publicVectors(t *testing.T) (func(string) wire.Request, func(string) wire.Response) {
	t.Helper()
	raw, err := os.ReadFile("../contracts/v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct{ Name, Input string }
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	packets := map[string][]byte{}
	for _, row := range rows {
		packets[row.Name] = []byte(row.Input)
	}
	return func(name string) wire.Request {
			t.Helper()
			q, err := wire.DecodeRequest(packets[name])
			if err != nil {
				t.Fatal(name, err)
			}
			return q
		}, func(name string) wire.Response {
			t.Helper()
			r, err := wire.DecodeResponse(packets[name])
			if err != nil {
				t.Fatal(name, err)
			}
			return r
		}
}

func openDemo(t *testing.T, create wire.Request) exec.Engine {
	t.Helper()
	e, err := demo.Factory().Open(create.Match, *create.Config, [32]byte{})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func write(t *testing.T, e exec.Engine, r wire.Request) exec.Outcome {
	t.Helper()
	out := e.Prepare(r, nil)
	if !out.Result.OK || out.Result.Receipt == nil || !out.Durable || out.Step == nil || out.Publish == nil {
		t.Fatalf("%s failed: %+v", r.Cmd, out.Result.Reject)
	}
	return out
}

func TestEngineTranscript(t *testing.T) {
	request, reply := publicVectors(t)
	create, commit := request("new"), request("commit")
	e := openDemo(t, create)
	first := write(t, e, create)
	if first.Result.Receipt.Events != [2]int64{1, 1} {
		t.Fatal("expected one creation event")
	}
	if err := first.Publish(); err != nil {
		t.Fatal(err)
	}
	before, err := e.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"view", "expand", "preview", "view"} {
		out := e.Prepare(request(cmd), nil)
		if out.Durable || out.Step != nil || out.Publish != nil {
			t.Fatal("read produced a write", cmd)
		}
		checkWire(t, out.Result, reply(cmd+"-reply"))
	}
	last := write(t, e, commit)
	checkWire(t, last.Result, reply("commit-reply"))
	if after, err := e.Checkpoint(); err != nil || !bytes.Equal(before, after) {
		t.Fatal("preview or unpublished commit changed the match", err)
	}
	if err := last.Publish(); err != nil {
		t.Fatal(err)
	}
	if err := last.Publish(); err == nil {
		t.Fatal("published a second terminal effect")
	}

	// Lose the reply. The test double retains one canonical response keyed
	// by the full request digest. H/S own this lookup in production.
	digest, err := wire.Digest(commit)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := wire.Canonical(last.Result)
	if err != nil {
		t.Fatal(err)
	}
	recovered := openDemo(t, create)
	if err := recovered.Replay(create, first.Result, first.Step); err != nil {
		t.Fatal(err)
	}
	if err := recovered.Replay(commit, last.Result, last.Step); err != nil {
		t.Fatal(err)
	}
	dispatch := func(r wire.Request) exec.Outcome {
		t.Helper()
		key, err := wire.Digest(r)
		if err != nil {
			t.Fatal(err)
		}
		if key != digest {
			return recovered.Prepare(r, nil)
		}
		retry, err := wire.DecodeResponse(saved)
		if err != nil {
			t.Fatal(err)
		}
		retry.Replayed = true
		return exec.Outcome{Result: retry}
	}
	want := reply("commit-reply")
	want.Replayed = true
	checkWire(t, dispatch(request("commit")).Result, want)
	stale := commit
	stale.CommandID = "another_finish_002"
	out := dispatch(stale)
	if out.Durable || out.Step != nil || out.Publish != nil || out.Result.ExitCode() != 3 {
		t.Fatal("stale finish produced a write or wrong exit", out.Result)
	}
	checkWire(t, out.Result, reply("stale-basis"))
	checkEnd := func(t *testing.T, engine exec.Engine) {
		t.Helper()
		checkWire(t, engine.Prepare(stale, nil).Result, reply("stale-basis"))
		log := engine.Prepare(request("log"), nil)
		checkWire(t, log.Result.Data, wire.LogData{After: 2, Events: want.Data.(wire.WriteData).Events})
	}
	checkEnd(t, e)
	checkEnd(t, recovered)
	t.Run("terminal checkpoint", func(t *testing.T) {
		after, err := e.Checkpoint()
		if err != nil {
			t.Fatal(err)
		}
		restored := openDemo(t, create)
		if err := restored.Restore(after, *last.Step); err != nil {
			t.Fatal(err)
		}
		checkEnd(t, restored)
	})
	t.Run("opening checkpoint", func(t *testing.T) {
		restored := openDemo(t, create)
		if err := restored.Restore(before, *first.Step); err != nil {
			t.Fatal(err)
		}
		// Transport IDs are excluded from game semantics and private step hashes.
		alternate := commit
		alternate.CommandID = "after_recovery_01"
		repeated := write(t, restored, alternate)
		checkWire(t, repeated.Step, last.Step)
		expected := reply("commit-reply")
		expected.Receipt.CommandID = alternate.CommandID
		checkWire(t, repeated.Result, expected)
		if err := repeated.Publish(); err != nil {
			t.Fatal(err)
		}
		checkEnd(t, restored)
	})
}

func TestEngineDenialsAndDamagedReplay(t *testing.T) {
	request, reply := publicVectors(t)
	bad := request("new")
	bad.Config.Scenario = "unsupported"
	out := openDemo(t, bad).Prepare(bad, nil)
	if r := out.Result.Reject; r == nil || r.Code != "INVALID_CONFIG" || out.Step != nil || out.Publish != nil {
		t.Fatal("invalid config", out.Result)
	}
	create, commit := request("new"), request("commit")
	e := openDemo(t, create)
	first := write(t, e, create)
	if err := first.Publish(); err != nil {
		t.Fatal(err)
	}
	extra := request("commit")
	extra.CommandID = "extra_step_00001"
	extra.Action.Path = append(extra.Action.Path, wire.Step{Name: "extra", IDs: []string{"finish"}})
	out = e.Prepare(extra, nil)
	r := out.Result.Reject
	if r == nil || r.Code != "ILLEGAL_ACTION" || !out.Durable || out.Step != nil || out.Publish != nil {
		t.Fatal("extra step", out.Result)
	}
	checkWire(t, r.RuleRef, wire.Refs{"DEMO:rules#1"})
	last := write(t, e, commit)
	broken := *last.Step
	broken.Facts = bytes.Replace(last.Step.Facts, []byte(`"body":{}`), []byte(`"body":{"extra":true}`), 1)
	if err := e.Replay(commit, last.Result, &broken); err == nil {
		t.Fatal("replayed an unknown fact field")
	}
	checkWire(t, e.Prepare(request("view"), nil).Result, reply("view-reply"))
	checkWire(t, write(t, e, commit).Result, reply("commit-reply"))
}
