package demo

import (
	"testing"
	"time"

	"bge.invalid/engine/host"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/wire"
)

func openTable(t *testing.T, dir string) (*host.Operator, *host.Grant) {
	t.Helper()
	o, err := host.Open(t.Context(), host.Config{Games: plugin.Compose(Game()), Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := o.Close(); err != nil {
			t.Error(err)
		}
	})
	g, code := o.Grant(host.Binding{Match: "m1", Seat: "A", Role: host.Principal, Create: true}, time.Minute)
	if code != "" {
		t.Fatal(code)
	}
	return o, g
}

func TestEngineTranscript(t *testing.T) {
	request, reply := publicVectors(t)
	dir := t.TempDir()
	o, g := openTable(t, dir)
	ctx := t.Context()
	if r := g.Do(ctx, request("new")); !r.OK || r.Receipt == nil || r.Receipt.Events != [2]int64{1, 1} {
		t.Fatal(r)
	}
	for _, cmd := range []string{"view", "expand", "preview", "view", "commit"} {
		checkWire(t, g.Do(ctx, request(cmd)), reply(cmd+"-reply"))
	}
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	_, g = openTable(t, dir)
	want := reply("commit-reply")
	want.Replayed = true
	checkWire(t, g.Do(ctx, request("commit")), want)
	stale := request("commit")
	stale.CommandID = "another_finish_002"
	checkWire(t, g.Do(ctx, stale), reply("stale-basis"))
}

func TestEngineDenialsAndDamagedReplay(t *testing.T) {
	request, reply := publicVectors(t)
	_, g := openTable(t, t.TempDir())
	ctx := t.Context()
	if r := g.Do(ctx, request("new")); !r.OK {
		t.Fatal(r)
	}
	extra := request("commit")
	extra.CommandID = "extra_step_00001"
	extra.Action.Path = append(extra.Action.Path, wire.Step{Name: "extra", IDs: []string{"finish"}})
	r := g.Do(ctx, extra)
	if r.Reject == nil || r.Reject.Code != "ILLEGAL_ACTION" {
		t.Fatal(r)
	}
	checkWire(t, r.Reject.RuleRef, wire.Refs{"DEMO:rules#1"})
	// A modified retry must never be accepted as a fresh write.
	modified := request("commit")
	modified.CommandID = extra.CommandID
	if r := g.Do(ctx, modified); r.Reject == nil || r.Reject.Code != "ID_REUSE" {
		t.Fatal(r)
	}
	checkWire(t, g.Do(ctx, request("view")), reply("view-reply"))
	checkWire(t, g.Do(ctx, request("commit")), reply("commit-reply"))
}
