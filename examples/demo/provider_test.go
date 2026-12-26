package demo

import (
	"encoding/json"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

func TestRegistration(t *testing.T) {
	f := Factory()
	pins := f.Versions
	if pins.Game != "DEMO" || pins.Config != "" || f.Privacy != "certified" || f.Open == nil {
		t.Fatal("invalid registration")
	}
	pins.Config = "match-specific"
	if !pins.Matches(pins) {
		t.Fatal("incomplete pins")
	}
}

func TestFactsOnlyRecovery(t *testing.T) {
	// No commands, snapshots or in-memory decisions are available at restart.
	const journal = `[{"audience":[],"body":{},"kind":"genesis","ruleRef":["DEMO:rules#1"],"ver":1},{"audience":["A"],"body":{},"kind":"ended","ruleRef":["DEMO:rules#1"],"ver":1}]`
	var facts []game.Fact
	if err := json.Unmarshal([]byte(journal), &facts); err != nil {
		t.Fatal(err)
	}
	g := provider{}
	var p position
	for i, f := range facts {
		next, err := g.Reduce(p, f)
		if err != nil {
			t.Fatal(err)
		}
		status, err := g.Status(next, "A")
		if err != nil || status.Terminal != (i == 1) {
			t.Fatal(status, err)
		}
		event, err := g.Redact(f, "A")
		if err != nil || (event != nil) != (i == 1) {
			t.Fatal(event, err)
		}
		if i == 0 {
			checkWire(t, status.Where, []string{"play"})
		} else if event.Kind != "ended" || !g.Allow("event", event.Kind, event.Fields) {
			t.Fatal(event)
		}
		if e, err := g.Redact(f, "B"); e != nil || err != nil {
			t.Fatal("foreign projection", e, err)
		}
		if again, err := g.Reduce(next, f); err == nil || again != next {
			t.Fatal("duplicate effect", f.Kind)
		}
		p = next
	}
	if p != terminal {
		t.Fatal(p)
	}
	for _, tc := range []struct {
		before position
		fact   game.Fact
	}{{"", facts[1]}, {terminal, facts[0]}, {"unknown", facts[1]}} {
		if after, err := g.Reduce(tc.before, tc.fact); err == nil || after != tc.before {
			t.Fatal("illegal transition", tc)
		}
	}
}

func TestClosedFacts(t *testing.T) {
	g := provider{}
	for _, kind := range []string{"genesis", "ended"} {
		p := position("")
		if kind == "ended" {
			p = play
		}
		for _, mutate := range []func(*game.Fact){
			func(f *game.Fact) { f.Kind = "unknown" },
			func(f *game.Fact) { f.Ver = 0 },
			func(f *game.Fact) { f.Ver++ },
			func(f *game.Fact) { f.RuleRef = nil },
			func(f *game.Fact) { f.RuleRef = wire.Refs{"DEMO:rules#2"} },
			func(f *game.Fact) { f.RuleRef = append(f.RuleRef, "DEMO:rules#1") },
			func(f *game.Fact) { f.Audience = nil },
			func(f *game.Fact) { f.Audience = append(f.Audience, "A") },
			func(f *game.Fact) { f.Audience = []string{"B"} },
			func(f *game.Fact) { f.Body = nil },
			func(f *game.Fact) { f.Body = []byte("null") },
			func(f *game.Fact) { f.Body = []byte("{") },
			func(f *game.Fact) { f.Body = []byte(`{"extra":1}`) },
			func(f *game.Fact) { f.Body = []byte("{}{}") },
		} {
			f, err := fact(kind)
			if err != nil {
				t.Fatal(err)
			}
			mutate(&f)
			if after, err := g.Reduce(p, f); err == nil || after != p {
				t.Fatalf("reduced malformed fact %+v", f)
			}
			if e, err := g.Redact(f, "A"); e != nil || err == nil {
				t.Fatalf("projected malformed fact %+v", f)
			}
		}
	}
	if g.Allow("entity", "ended", nil) || g.Allow("panel", "ended", nil) ||
		g.Allow("event", "genesis", nil) || g.Allow("event", "ended", wire.Fields{"extra": true}) {
		t.Fatal("unregistered projection allowed")
	}
}

func TestSnapshotCodec(t *testing.T) {
	g := provider{}
	for _, p := range []position{play, terminal} {
		b, err := g.Encode(p)
		if err != nil || string(b) != `{"position":"`+string(p)+`","ver":1}` {
			t.Fatalf("encode %q: %s %v", p, b, err)
		}
		got, err := g.Decode(b)
		if err != nil || got != p {
			t.Fatal(got, err)
		}
	}
	for _, p := range []position{"", "unknown"} {
		if _, err := g.Encode(p); err == nil {
			t.Fatal("encoded invalid position", p)
		}
	}
	for _, invalid := range []string{
		"", "null", "{}", `{"position":"play"}`, `{"position":"play","ver":2}`,
		`{"position":"other","ver":1}`, `{"extra":0,"position":"play","ver":1}`,
		`{"position":"play","ver":1,"ver":1}`, `{"position":"terminal","ver":1}{}`,
	} {
		if _, err := g.Decode([]byte(invalid)); err == nil {
			t.Fatal("decoded invalid snapshot", invalid)
		}
	}
}

func TestDecisionBinding(t *testing.T) {
	g := provider{}
	request, _ := publicVectors(t)
	r := request("commit")
	for _, tc := range []struct{ viewer, key string }{{"B", "finish"}, {"A", "other"}, {"A", ""}} {
		_, err := g.Expand(play, tc.viewer, tc.key, r.Basis, nil, nil)
		checkReject(t, err, "ILLEGAL_PREFIX", "kind")
		_, err = play.apply(tc.viewer, tc.key, *r.Action)
		checkReject(t, err, "ILLEGAL_ACTION", "kind")
	}
}
