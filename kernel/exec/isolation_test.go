package exec_test

import (
	"bytes"
	"testing"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

// Deliberately return the same buffers for both seats, keep the last
// decision and mutate a retained Reduce argument on the next callback.
type reusingProvider struct {
	fixture
	view    wire.View
	owner   string
	where   []string
	last    []exec.Decision
	allowed wire.Fields
	fact    exec.Fact
	corrupt string
}

func (p *reusingProvider) Reduce(s state, f exec.Fact) (state, error) {
	next, err := p.fixture.Reduce(s, f)
	p.fact = f
	if p.corrupt == "reduce" {
		f.RuleRef[0] = "T:rules#2"
	}
	return next, err
}

func (p *reusingProvider) Status(s state, seat string) (exec.Status, error) {
	clear(p.fact.Body)
	p.where[0] = seat
	if seat == "A" {
		s.Draft["B"] = 999
	}
	return exec.Status{Where: p.where}, nil
}

func (p *reusingProvider) Observe(s state, seat string) (wire.View, error) {
	p.owner = seat
	p.view.Entities[0].Facets["seat"] = seat
	p.view.Tracks[0].Value = s.Draft[seat]
	p.view.Panels[0].Props["seat"] = seat
	return p.view, nil
}

func (p *reusingProvider) Decisions(s state, seat string) ([]exec.Decision, error) {
	d, err := p.fixture.Decisions(s, seat)
	if seat == "A" {
		p.last = d
	}
	return d, err
}

func (p *reusingProvider) Allow(ns, kind string, fields wire.Fields) bool {
	p.allowed = fields
	if p.corrupt == "allow" {
		fields["hidden"] = canary
	}
	return true
}

func TestProviderBufferIsolation(t *testing.T) {
	for _, fault := range []string{"", "allow", "reduce"} {
		p := &reusingProvider{where: []string{"start"}, corrupt: fault}
		p.view = wire.View{
			Zones:    []wire.Zone{{ID: "z", Kind: "space", Owner: &p.owner}},
			Entities: []wire.Entity{{ID: "e", Kind: "unit", At: "z", Owner: &p.owner, Facets: wire.Fields{}}},
			Tracks:   []wire.Track{{ID: "t", Max: 1000}},
			Panels:   []wire.Panel{{ID: "p", Widget: "summary", Props: wire.Fields{}}},
			Prompts:  make([]wire.Prompt, 0, 1),
		}
		versions := kernel.Versions{Game: "T", GameBuild: "1", ProviderBuild: "2", Data: "3", Index: "4", Ledger: "5", Storage: "storage-v1", Canon: "canon-v1", RNG: "rng-v1"}
		f := exec.Bind[state](p, versions, "certified")
		cfg := wire.Config{Scenario: "any", Seats: []string{"A", "B"}}
		e, err := f.Open("m", cfg, [32]byte{})
		if err != nil {
			t.Fatal(err)
		}
		r := request("new", "A")
		r.Game, r.CommandID, r.Config = "T", "test_create_0001", &cfg
		o := e.Prepare(r, nil)
		if fault != "" {
			checkCode(t, o.Result, "PROVIDER_FAULT")
			if o.Durable || o.Publish != nil || o.Step != nil {
				t.Fatal("invalid proposal")
			}
			continue
		}
		if !o.Result.OK || o.Step == nil || o.Publish == nil || o.Publish() != nil {
			t.Fatal("creation failed")
		}
		before := checkpoint(t, e)
		p.owner, p.where[0] = "B", canary
		p.allowed["hidden"] = canary
		p.view.Entities[0].Facets["seat"] = canary
		p.view.Tracks[0].Value = 1
		p.view.Panels[0].Props["seat"] = canary
		p.view.Prompts[:1][0].ID = canary
		p.last[0].Tags[0], p.last[0].RuleRef[0] = canary, canary
		p.last[0].Window.Members[0] = canary
		p.last[0].Key = canary
		clear(o.Step.Projections)
		for _, seat := range cfg.Seats {
			out := e.Prepare(request("view", seat), nil).Result
			if !out.OK || bytes.Contains(encoded(t, out), []byte(canary)) {
				t.Fatal("retained alias")
			}
			v := out.Data.(wire.ViewData).View
			if *v.Zones[0].Owner != seat || *v.Entities[0].Owner != seat || v.Entities[0].Facets["seat"] != seat ||
				v.Panels[0].Props["seat"] != seat || v.Tracks[0].Value != 0 || out.Now.Where[0] != seat {
				t.Fatal("one seat changed another observation")
			}
		}
		if !bytes.Equal(before, checkpoint(t, e)) || !e.Prepare(move("A", "p1@1", "pass", 1), nil).Result.OK {
			t.Fatal("published state or decision was retained")
		}
	}
}
