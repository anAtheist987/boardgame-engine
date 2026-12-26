package demo

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

// Compare the complete wire value, including empty lists encoded from nil.
func checkWire(t *testing.T, got, want any) {
	t.Helper()
	a, err := wire.Canonical(got)
	if err != nil {
		t.Fatal(err)
	}
	b, err := wire.Canonical(want)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatalf("got %s, want %s (error %v)", a, b, err)
	}
}

func publicVectors(t *testing.T) (func(string) wire.Request, func(string) wire.Response) {
	t.Helper()
	raw, err := os.ReadFile("../../contracts/v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct{ Name, Input string }
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	packets := make(map[string][]byte)
	for _, v := range vectors {
		packets[v.Name] = []byte(v.Input)
	}
	request := func(name string) wire.Request {
		t.Helper()
		r, err := wire.DecodeRequest(packets[name])
		if err != nil {
			t.Fatal(name, err)
		}
		return r
	}
	reply := func(name string) wire.Response {
		t.Helper()
		r, err := wire.DecodeResponse(packets[name])
		if err != nil {
			t.Fatal(name, err)
		}
		return r
	}

	return request, reply
}

func TestPublicVectors(t *testing.T) {
	request, reply := publicVectors(t)
	g := provider{}
	create := request("new")
	first, err := start(*create.Config)
	if err != nil {
		t.Fatal(err)
	}
	p, err := g.Reduce("", first)
	if err != nil || p != play {
		t.Fatal(p, err)
	}
	expand := request("expand")
	commit := request("commit")
	// Check twice, mutating the first projections before requesting the next.
	for range 2 {
		ds, err := g.Decisions(p, create.Seat)
		if err != nil {
			t.Fatal(err)
		}
		if len(ds) != 1 || !game.ValidDecision(ds[0]) || ds[0].Context == "" {
			t.Fatal(ds)
		}
		d := ds[0]
		v, err := g.Observe(p, create.Seat)
		if err != nil || len(v.Prompts) != 0 {
			t.Fatal(v, err)
		}
		// The host assigns prompt IDs and versions. Check the provider's
		// contribution here and the full issued prompt in TestEngineTranscript.
		v.Prompts = []wire.Prompt{{ID: "p1", Ver: 1, Seat: create.Seat, Join: d.Join, Tags: d.Tags, RuleRef: d.RuleRef}}
		checkWire(t, v, reply("view-reply").Data.(wire.ViewData).View)
		node, err := g.Expand(p, expand.Seat, d.Key, expand.Basis, expand.Path, expand.Cursor)
		if err != nil {
			t.Fatal(err)
		}
		checkWire(t, node, reply("expand-reply").Data.(wire.ExpandData).Node)
		leaf := node.Options[0]
		action := wire.Action{Kind: leaf.ID, Path: leaf.Path}
		checkWire(t, action, request("preview").Action)
		f, err := p.apply(expand.Seat, d.Key, action)
		if err != nil {
			t.Fatal(err)
		}
		event, err := g.Redact(f, expand.Seat)
		if err != nil || event == nil {
			t.Fatal(event, err)
		}
		checkWire(t, wire.PreviewData{Events: []wire.VisibleEvent{*event}}, reply("preview-reply").Data)
		ds[0].Tags[0] = "changed"
		ds[0].RuleRef[0] = "changed"
		leaf.Path[0].IDs[0] = "changed"
		node.Slot.RuleRef[0] = "changed"
		*node.Total = 0
		event.Fields["extra"] = true
		event.RuleRef[0] = "changed"

		last, err := p.apply(commit.Seat, d.Key, *commit.Action)
		if err != nil {
			t.Fatal(err)
		}
		checkWire(t, last, f)
		end, err := g.Reduce(p, last)
		if err != nil || end != terminal {
			t.Fatal(end, err)
		}
		if duplicate, err := end.apply(commit.Seat, d.Key, *commit.Action); err == nil || duplicate.Kind != "" {
			t.Fatal("finish consumed twice")
		}
		if _, err := g.Expand(end, commit.Seat, d.Key, commit.Basis, nil, nil); err == nil {
			t.Fatal("terminal root still expands")
		}
	}
}

func checkReject(t *testing.T, err error, code, slot string) {
	t.Helper()
	if !reflect.DeepEqual(err, game.Reject(code, slot, wire.Refs{"DEMO:rules#1"})) {
		t.Fatalf("expected rule 1 rejection at %s, got %#v", slot, err)
	}
}

func TestInvalidConfig(t *testing.T) {
	for _, tc := range []struct {
		config wire.Config
		slot   string
	}{
		{wire.Config{Scenario: "Single", Seats: []string{"A"}}, "scenario"},
		{wire.Config{Scenario: "single"}, "seats"},
		{wire.Config{Scenario: "single", Seats: []string{"B"}}, "seats"},
		{wire.Config{Scenario: "single", Seats: []string{"A", "B"}}, "seats"},
		{wire.Config{Scenario: "single", Seats: []string{"A"}, Variants: wire.Fields{"extra": false}}, "variants"},
	} {
		f, err := start(tc.config)
		checkReject(t, err, "INVALID_CONFIG", tc.slot)
		if f.Kind != "" {
			t.Fatalf("invalid setup returned %+v", f)
		}
	}
}

func TestOnlyRootExpands(t *testing.T) {
	g := provider{}
	for _, id := range []string{"finish", "other"} {
		node, err := g.Expand(play, "A", "finish", "p1@1", wire.Path{{Name: "kind", IDs: []string{id}}}, nil)
		checkReject(t, err, "ILLEGAL_PREFIX", "kind")
		if len(node.Options) != 0 {
			t.Fatal("unexpected continuation")
		}
	}
	cursor := "next"
	if _, err := g.Expand(play, "A", "finish", "p1@1", nil, &cursor); !reflect.DeepEqual(err, game.Reject("BAD_CURSOR", "", wire.Refs{"BGE:wire#cursor"})) {
		t.Fatal("exact node accepted a cursor")
	}
	if ds, err := g.Decisions(play, "B"); err != nil || len(ds) != 0 {
		t.Fatal("foreign prompt visible")
	}
}

func TestMalformedActionsHaveNoEffect(t *testing.T) {
	step := wire.Step{Name: "kind", IDs: []string{"finish"}}
	n := wire.Int(1)
	for _, a := range []wire.Action{
		{},
		{Kind: "finish"},
		{Kind: "other", Path: wire.Path{step}},
		{Kind: "other", Path: wire.Path{{Name: "kind", IDs: []string{"other"}}}},
		{Kind: "finish", Path: wire.Path{{Name: "kind"}}},
		{Kind: "finish", Path: wire.Path{{Name: "other", IDs: step.IDs}}},
		{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"other"}}}},
		{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish", "other"}}}},
		{Kind: "finish", Path: wire.Path{{Name: "kind", Number: &n, IDs: step.IDs}}},
		{Kind: "finish", Path: wire.Path{step, {Name: "extra", Number: &n}}},
	} {
		f, err := play.apply("A", "finish", a)
		checkReject(t, err, "ILLEGAL_ACTION", "kind")
		if f.Kind != "" {
			t.Fatalf("malformed action had an effect: %+v", a)
		}
	}
}
