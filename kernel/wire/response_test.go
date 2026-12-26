package wire

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestWireVectors(t *testing.T) {
	packet, err := os.ReadFile("../../contracts/v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct{ Name, Kind, Input, Canonical, Digest string }
	if err = json.Unmarshal(packet, &vectors); err != nil || len(vectors) != 33 {
		t.Fatalf("got %d vectors, want 33 (%v)", len(vectors), err)
	}
	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			input := []byte(v.Input)
			var value any
			var err error
			switch v.Kind {
			case "request":
				value, err = DecodeRequest(input)
			case "response":
				value, err = DecodeResponse(input)
			case "value":
				value = json.RawMessage(input)
				if b, e := CanonicalJSON(input); e != nil || string(b) != v.Canonical {
					t.Error("wrong canonical JSON")
				}
			default:
				t.Fatal("unknown vector kind")
			}
			if err != nil {
				t.Fatal(err)
			}
			if b, e := Canonical(value); e != nil || string(b) != v.Canonical {
				t.Error("canonical bytes differ")
			}
			if digest, e := Digest(value); e != nil || digest != v.Digest {
				t.Error("digest differs")
			}
		})
	}
}

// Check decoded state too. Reapplying defaults in Canonical could mask a missing field.
func TestRequestDefaults(t *testing.T) {
	decode := func(s string) Request {
		t.Helper()
		r, err := DecodeRequest([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	const seat = `{"v":1,"match":"m","seat":"A","cmd":`
	if r := decode(seat + `"expand","basis":"p@1"}`); r.Path == nil || len(r.Path) != 0 || r.Cursor != nil {
		t.Error("expand defaults")
	}
	if r := decode(seat + `"log"}`); r.After == nil || *r.After != 0 || r.Limit != 50 {
		t.Error("log defaults")
	}
	if r := decode(`{"v":1,"cmd":"rule","game":"G","grep":""}`); r.Grep == nil || r.Regex {
		t.Error("grep defaults")
	}
	p := decode(seat + `"table","op":"configure","commandId":"demo_policy_0001","policy":{}}`).Policy
	if p == nil || p.Level != "L2" || p.Enabled || p.Overrides == nil || p.Orders == nil || len(p.Overrides)+len(p.Orders) != 0 {
		t.Error("policy defaults")
	}
	wait := seat + `"wait","timeout":1`
	if a := decode(wait + `,"after":0}`).After; a == nil || *a != 0 || decode(wait+"}").After != nil {
		t.Error("wait omitted after versus zero")
	}
}

func TestNestedResponses(t *testing.T) {
	// Encode the fixture without response validation, then exercise both boundaries.
	type plain Response
	check := func(name string, ok bool, d Data, receipt *CommitReceipt) {
		t.Run(name, func(t *testing.T) {
			r := Response{V: 1, OK: true, Rev: 1, Data: d, Receipt: receipt}
			packet, err := Canonical(plain(r))
			if err != nil {
				t.Fatal("invalid fixture", err)
			}
			b, e := Canonical(r)
			if (e == nil) != ok || (!ok && (b != nil || ErrorCode(e) != "USAGE")) {
				t.Error("Canonical acceptance or error mismatch")
			}
			out, e := DecodeResponse(packet)
			if (e == nil) != ok || (!ok && (out.Data != nil || ErrorCode(e) != "USAGE")) {
				t.Error("DecodeResponse acceptance or error mismatch")
			}
		})
	}
	bad := func(name string, d Data) { check(name, false, d, nil) }
	good := func(name string, d Data) { check(name, true, d, nil) }
	refs := Refs{"DEMO:rules#1"}
	prompt := Prompt{ID: "p", Ver: 1, Seat: "A", Join: "ordered", Tags: []Tag{"forced"}, RuleRef: refs}
	view := View{Prompts: []Prompt{prompt}}
	good("view", ViewData{View: view, Privacy: "certified", Controls: []Control{{Kind: "undo", Basis: "ctl.undo@1"}}})
	for _, tc := range []struct {
		name   string
		change func(*Prompt)
	}{
		{"zero version", func(p *Prompt) { p.Ver = 0 }},
		{"invalid join", func(p *Prompt) { p.Join = "nonsense" }},
		{"invalid seat", func(p *Prompt) { p.Seat = " A" }},
		{"empty tags", func(p *Prompt) { p.Tags = nil }},
		{"unknown tag", func(p *Prompt) { p.Tags = []Tag{"manual"} }},
		{"exclusive tag", func(p *Prompt) { p.Tags = []Tag{"mechanical", "forced"} }},
		{"duplicate tags", func(p *Prompt) { p.Tags = []Tag{"strategic", "strategic"} }},
		{"duplicate refs", func(p *Prompt) { p.RuleRef = Refs{refs[0], refs[0]} }},
	} {
		p := prompt
		tc.change(&p)
		bad(tc.name, ViewData{View: View{Prompts: []Prompt{p}}, Privacy: "certified"})
	}
	invalidID := "!bad"
	good("nullable owners", &WaitData{View: View{
		Entities: []Entity{{ID: "e", Kind: "unit", At: "z", Facets: Fields{"value": int64(-1)}}},
		Zones:    []Zone{{ID: "z", Kind: "zone"}},
		Tracks:   []Track{{ID: "t", Min: -2, Value: -2, Max: 2}},
		Panels:   []Panel{{ID: "panel", Widget: "list"}},
	}})
	bad("owner", WaitData{View: View{Zones: []Zone{{ID: "z", Kind: "zone", Owner: &invalidID}}}})
	bad("entity location", WaitData{View: View{Entities: []Entity{{ID: "e", Kind: "unit", At: "!"}}}})
	bad("track bounds", WaitData{View: View{Tracks: []Track{{ID: "t", Value: 3, Max: 2}}}})
	bad("panel widget", WaitData{View: View{Panels: []Panel{{ID: "p", Widget: ""}}}})
	bad("duplicate prompts", WaitData{View: View{Prompts: []Prompt{prompt, prompt}}})
	bad("control basis", ViewData{Privacy: "certified", Controls: []Control{{Kind: "undo", Basis: "ctl.amend@1"}}})
	event := VisibleEvent{Kind: "ended", Source: "engine", RuleRef: refs}
	good("hidden stop", PreviewData{Events: []VisibleEvent{event}, Stop: &Stop{Reason: "hidden", RuleRef: refs}, Irreversible: true})
	bad("event refs", PreviewData{Events: []VisibleEvent{{Kind: "ended", Source: "engine"}}})
	bad("event source", PreviewData{Events: []VisibleEvent{{Kind: "ended", Source: "player", RuleRef: refs}}})
	bad("stop reason", PreviewData{Stop: &Stop{Reason: "pause", RuleRef: refs}, Irreversible: true})
	bad("stop reference", PreviewData{Stop: &Stop{Reason: "random", RuleRef: Refs{"bad"}}, Irreversible: true})
	bad("reversible stop", PreviewData{Stop: &Stop{Reason: "other-seat", RuleRef: refs}})
	batch := []StreamEvent{{EventID: 1, Rev: 1, Event: event}, {EventID: 2, Rev: 1, Event: event}}
	good("log", LogData{Events: batch, After: 2})
	bad("log watermark", LogData{Events: batch, After: 1})
	bad("stream event ID", LogData{Events: []StreamEvent{{Rev: 1, Event: event}}})
	bad("stream revision", LogData{Events: []StreamEvent{{EventID: 1, Event: event}}, After: 1})
	h, _ := Digest(View{})
	receipt := &CommitReceipt{CommandID: "demo_finish_0001", Rev: 1, Events: [2]Pos{1, 1}, ViewHash: h}
	check("empty write", false, WriteData{}, receipt)
	check("write event refs", false, WriteData{Events: []StreamEvent{{EventID: 1, Rev: 1, Event: VisibleEvent{Kind: "end", Source: "engine"}}}}, receipt)
	check("receipt range mismatch", false, WriteData{Events: batch}, receipt)
	receipt.Events[1] = 2
	check("inclusive receipt range", true, WriteData{Events: batch}, receipt)

	zero, one, negative := int64(0), int64(1), int64(-1)
	ranged := ActionNode{Slot: Slot{Name: "n", Kind: "int", RuleRef: refs, Min: &negative, Max: &one, Step: &one}, Completeness: "ranged"}
	good("range", ExpandData{Node: ranged})
	ranged.Slot.Step = &zero
	bad("zero step", ExpandData{Node: ranged})
	opt := Option{ID: "a", Path: Path{{Name: "kind", IDs: []ID{"a"}}}, Leaf: true}
	node := ActionNode{Slot: Slot{Name: "kind", Kind: "enum", RuleRef: refs}, Options: []Option{opt}, Total: &zero, Completeness: "exact"}
	bad("wrong exact total", ExpandData{Node: node})
	node.Total = &one
	node.Options[0].Path = Path{{Name: "kind", IDs: []ID{"a"}, Number: &zero}}
	bad("ambiguous step", ExpandData{Node: node})
	node.Options[0] = opt
	node.Completeness = "paged"
	node.Total = nil
	good("paged", ExpandData{Node: node})
	node.Cursor = &invalidID // cursors are opaque strings
	good("paged cursor", ExpandData{Node: node})
	node.Cursor = nil
	node.Slot = Slot{Name: "s", Kind: "subset", RuleRef: refs, Min: &zero, Max: &one}
	node.Completeness = "ranged"
	node.Options[0].Path = append(opt.Path, Step{Name: "s", IDs: []ID{"a"}})
	bad("subset leaf", ExpandData{Node: node})
	node.Options[0].Leaf = false
	good("subset hint", ExpandData{Node: node})
	node.Cursor = &invalidID
	bad("ranged cursor", ExpandData{Node: node})

	ch := Channel{ID: "c", Kind: "staff", Window: "w", Members: []ID{"A"}}
	status := StatusData{Policy: Policy{Level: "L2"}, Channels: []Channel{ch}}
	good("unlimited", status)
	status.Channels[0].Remaining = &negative
	bad("negative remaining", status)
	status.Channels[0].Remaining = nil
	status.Channels[0].Members = []ID{"A", "A"}
	bad("duplicate members", status)
	msg := Message{MessageID: 1, Seat: "A", Window: "w", Text: strings.Repeat("界", 1000)}
	good("1000 characters", InboxData{Messages: []Message{msg}, After: 1})
	msg.Text += "a"
	bad("oversize message", InboxData{Messages: []Message{msg}, After: 1})
	msg.Text = "ok"
	msg.MessageID = 0
	bad("message ID", InboxData{Messages: []Message{msg}})
	bad("check code", DoctorData{Checks: []Check{{ID: "probe", Code: "bad code"}}})
	bad("hit ref", GrepData{Hits: []Hit{{Ref: "bad"}}})
	bad("chain refs", WhyData{RuleRef: refs, Chain: []ChainStep{{Operation: "move"}}})
	entry := Entry{Ref: refs[0], Scheme: "decimal", Kind: "rule", Pages: []Pos{1}, Hash: h}
	ruling := Ruling{ID: "DEMO-R0001", Game: "DEMO", Question: "Why?", SourceTier: "rulebook", Citations: []Citation{{Ref: refs[0], Edition: "1", Locator: "p1"}}, Status: "open", Affects: refs}
	good("open ruling", RuleData{Entry: entry, Rulings: []Ruling{ruling}})
	ruling.Decision = &invalidID
	bad("open decision", WhyData{RuleRef: refs, Rulings: []Ruling{ruling}})
	ruling.Status, ruling.Tests = "confirmed", []string{"ledger-check"}
	good("resolved ruling", WhyData{RuleRef: refs, Rulings: []Ruling{ruling}, Chain: []ChainStep{{Operation: "move", RuleRef: refs}}})
	entry.Pages = []Pos{1, 1}
	bad("duplicate pages", RuleData{Entry: entry})
}
