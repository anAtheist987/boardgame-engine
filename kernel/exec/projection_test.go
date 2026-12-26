package exec

import (
	"slices"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func smallCatalog(namespace, kind string, f wire.Fields) bool {
	return (namespace == "entity" && kind == "unit" || namespace == "panel" && kind == "sheet" || namespace == "event" && kind == "move") &&
		(len(f) == 0 || len(f) == 1 && f["value"] != nil)
}

func TestProjectionGuards(t *testing.T) {
	good := func() wire.View {
		return wire.View{
			Zones:    []wire.Zone{{ID: "z", Kind: "space"}},
			Entities: []wire.Entity{{ID: "x", Kind: "unit", At: "z"}, {ID: "y", Kind: "unit", At: "x"}},
			Panels:   []wire.Panel{{ID: "p", Widget: "sheet", Props: wire.Fields{"value": "visible"}}},
			Tracks:   []wire.Track{{ID: "t", Value: 1, Min: 0, Max: 2}},
		}
	}
	seats := []string{"A"}
	if !validView(good(), seats, smallCatalog) {
		t.Fatal("valid view")
	}
	badOwner := "other"
	for i, mutate := range []func(*wire.View){
		func(v *wire.View) { v.Entities[0].At = "y" },
		func(v *wire.View) { v.Entities[0].At = "absent" },
		func(v *wire.View) { v.Entities[0].ID = "z" },
		func(v *wire.View) { v.Entities[0].Owner = &badOwner },
		func(v *wire.View) { v.Zones[0].Owner = &badOwner },
		func(v *wire.View) { v.Tracks[0].Value = 3 },
		func(v *wire.View) { v.Tracks = append(v.Tracks, v.Tracks[0]) },
		func(v *wire.View) { v.Panels[0].Props["private"] = "canary" },
		func(v *wire.View) { v.Panels[0].Widget = "unregistered" },
		func(v *wire.View) { v.Panels[0].Props["value"] = []byte("private") },
		func(v *wire.View) { v.Entities[0].Facets = wire.Fields{"value": struct{ Secret string }{"secret"}} },
	} {
		v := good()
		mutate(&v)
		if validView(v, seats, smallCatalog) {
			t.Fatalf("invalid projection %d allowed", i)
		}
	}
	e := wire.VisibleEvent{Kind: "move", Source: "engine", RuleRef: wire.Refs{"S:rules#1"}}
	if !validEvent(e, smallCatalog) {
		t.Fatal("event rejected")
	}
	e.Fields = wire.Fields{"private": "canary"}
	if validEvent(e, smallCatalog) {
		t.Fatal("event leak")
	}
}

func TestSilentProjection(t *testing.T) {
	makeView := func() projection {
		p, err := project(observation{Where: []string{"play"}}, Issuer{Seat: "A"}, []string{"A"}, "certified", false, true, smallCatalog)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	old := makeView()
	events, err := old.batch(projection{}, 0, false, nil)
	if err != nil || len(events) != 1 || events[0].Kind != "created" {
		t.Fatal("missing creation")
	}
	same := makeView()
	if events, err = same.batch(old, 1, false, nil); err != nil || len(events) != 0 || same.Data.Controls[0].Basis != "ctl.undo@1" {
		t.Fatal("silent transaction leaked")
	}
	if events, err = same.batch(old, 1, true, nil); err != nil || len(events) != 1 || events[0].Kind != "ack" || same.Data.Controls[0].Basis != "ctl.undo@2" {
		t.Fatal("writer acknowledgement")
	}
	for _, mutate := range []func(*projection){
		func(p *projection) { p.Now.Where = []string{"another"} },
		func(p *projection) { p.Data.Controls = nil },
		func(p *projection) { p.Data.View.Tracks = []wire.Track{{ID: "t", Max: 1}} },
	} {
		p := makeView()
		mutate(&p)
		if events, err = p.batch(old, 1, false, nil); err != nil || len(events) != 1 || events[0].Kind != "changed" {
			t.Fatal("missing automatic change")
		}
	}
}

func TestTypedEnvelope(t *testing.T) {
	p := position{match: "m1", seat: "A", rev: 2, projection: projection{Now: wire.Now{Where: []string{"terminal"}}}}
	events, err := Progress{{Seq: 1, Events: 1}}.Number([]wire.VisibleEvent{notice("ended")})
	if err != nil {
		t.Fatal(err)
	}
	r := detached(p.written("test_commit_0001", events, false))
	if !r.OK || r.Receipt.Events != [2]int64{2, 2} || r.Receipt.ViewHash != "sha256:a9aa1c7908d5f301380857af66fa90ec54c4fdada6c8f6d722664013a66ba8e9" || len(r.Next) != 0 {
		t.Fatal("receipt")
	}
	if f := p.failure("NOT_YOURS"); f.Rev != 0 || len(f.Now.Where) > 0 {
		t.Fatal("unauthorized position")
	}
	if f := p.failure("STALE_BASIS"); f.ExitCode() != 3 || f.Rev != 2 || !slices.Equal(f.Reject.Fix, []string{"bge view -m m1 -s A"}) {
		t.Fatal("stale hint")
	}
	p.Now.Where = []string{strings.Repeat("x", 96), strings.Repeat("z", 96)}
	p.Data.Privacy = "certified"
	if r := p.success(p.Data); len(r.Now.Where) != 0 || !slices.Equal(r.Next, []string{"bge view -m m1 -s A"}) {
		t.Fatal("oversized hint")
	}
}
