package client

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode"

	"bge.invalid/engine/seat/pilot"
	"bge.invalid/engine/kernel/wire"
)

func humanReport(t *testing.T, r wire.Response) string {
	t.Helper()
	var out bytes.Buffer
	if exit := Write(&out, r, true); exit != r.ExitCode() {
		t.Fatalf("human exit %d, want %d", exit, r.ExitCode())
	}
	got := out.String()
	if strings.ContainsAny(got, "{}") || !strings.HasSuffix(got, "\n") ||
		strings.IndexFunc(got, func(r rune) bool { return r != '\n' && !unicode.IsPrint(r) }) >= 0 {
		t.Fatalf("unsafe terminal output %q", got)
	}
	return got
}

func TestHumanReports(t *testing.T) {
	seat := "A"
	ref := wire.Refs{demoRef}
	v := wire.View{
		Zones:    []wire.Zone{{ID: "camp", Kind: "area", Owner: &seat}},
		Entities: []wire.Entity{{ID: "unit", Kind: "troop", At: "camp", Facets: wire.Fields{"z": int64(9), "a": true}}},
		Panels:   []wire.Panel{{ID: "selection", Widget: "choice", Props: wire.Fields{"name": "row1"}}},
		Tracks:   []wire.Track{{ID: "cost", Value: 2, Min: -3, Max: 8}},
		Prompts:  []wire.Prompt{prompt("p1")},
	}
	entry := wire.Entry{Ref: demoRef, Scheme: "decimal", Kind: "rule", Path: []string{"Part one"}, Title: "End", Pages: []int64{2, 5}, Text: "Finish here.", Xrefs: []string{"X:rule#1"}, Amends: []string{"X:rule#2"}, Flags: []string{"flag"}, Hash: "digest"}
	decision := "Accepted"
	ruling := wire.Ruling{ID: "X-R0001", Status: "resolved", Question: "Which?", Decision: &decision, SourceTier: "book", Affects: ref,
		Citations: []wire.Citation{{Ref: demoRef, Edition: "first", Locator: "page 2"}}, Tests: []string{"sample"}}
	ack := wire.Ack{CommandID: "example_ack_00001"}
	policy := wire.Policy{Enabled: true, Level: "L2", Overrides: map[string]string{"war": "L0"}, Orders: []wire.Order{{Kind: "move", Source: "slot", Field: "range", Op: "le", Value: int64(7)}}}
	cursor := "next-page"
	d := exact("kind", option("finish", true, ids("kind", "finish")))
	d.Node.Completeness, d.Node.Cursor = "paged", &cursor
	for _, tc := range []struct {
		data wire.Data
		want []string
	}{
		{wire.ViewData{Privacy: "uncertified", View: v, Controls: []wire.Control{{Kind: "undo", Basis: "ctl.undo@4"}}}, []string{"Warning", "camp (area)", "owner A", "unit (troop) at camp", "a=true  z=9", "cost = 2", "-3..8", "selection", "row1", "1. Prompt p1@1", "2. Control undo", "ctl.undo@4"}},
		{d, []string{"paged", "1. Pick finish", "kind=[finish]", cursor}},
		{wire.PreviewData{}, []string{"Nothing has been submitted", "no irreversible step", "undo unavailable", "No visible events", "Preview complete"}},
		{wire.PreviewData{Irreversible: true}, []string{"Nothing has been submitted", "irreversible", "cannot be undone"}},
		{wire.LogData{After: 10}, []string{"0 events", "after 10"}},
		{wire.WaitData{TimedOut: true, View: v}, []string{"No update arrived before the timeout", "p1@1"}},
		{wire.WaitData{View: v}, []string{"Wait ended", "p1@1"}},
		{wire.DoctorData{Version: "v1", Checks: []wire.Check{{ID: "index", OK: true, Code: "OK"}}}, []string{"checks", "index", "ok=true"}},
		{wire.RuleData{Entry: entry, Errata: []wire.Entry{entry}, FAQ: []wire.Entry{entry}, Rulings: []wire.Ruling{ruling}, Effective: ref}, []string{"Rule", "2, 5", "Part one", "Finish here.", "digest", "flag", "Errata", "FAQ", "first", "page 2", "X-R0001", "Accepted", "Effective", demoRef}},
		{wire.GrepData{Hits: []wire.Hit{{Ref: demoRef, Title: "End"}}}, []string{"1. " + demoRef, "End"}},
		{wire.WhyData{RuleRef: ref, Chain: []wire.ChainStep{{Operation: "score", RuleRef: ref, Before: wire.Fields{"n": 1}, After: wire.Fields{"n": 2}}}, Rulings: []wire.Ruling{ruling}}, []string{"score", "n=1", "n=2", "Which?"}},
		{wire.StatusData{LeaseMs: 12, Delegated: true, Policy: policy, Channels: []wire.Channel{{ID: "talk", Kind: "bloc", Members: []string{"A", "B"}, Window: "now", Remaining: num(2)}, {ID: "free"}}}, []string{"12 ms", "delegated true", "war", "L0", "slot.range le 7", "talk", "now", "remaining 2", "A, B", "unlimited"}},
		{wire.ActivityData{LeaseMs: 11, Ack: ack}, []string{"11 ms", ack.CommandID}},
		{wire.ConfigureData{Policy: policy, Ack: ack}, []string{"L2", "enabled true", ack.CommandID}},
		{wire.RevokeData{Ack: ack}, []string{"Delegated false", ack.CommandID}},
		{wire.SendData{MessageID: 5, Ack: ack}, []string{"message 5", ack.CommandID}},
		{wire.InboxData{Messages: []wire.Message{{MessageID: 8, Seat: "A", Window: "now", Text: "hello"}}, After: 8}, []string{"#8", "A", "now", "hello", "after 8"}},
	} {
		containsAll(t, humanReport(t, success(4, tc.data)), tc.want...)
	}
	w := written(wire.Request{CommandID: ack.CommandID}, 4)
	w.Replayed = true
	containsAll(t, humanReport(t, w), "replayed", "Receipt", ack.CommandID, "#4 rev 4", "score=7")
}

func TestTerminalTextStaysOnItsLine(t *testing.T) {
	const untrusted = "plain\nForged\r\x1b[2J\x9b\u202e\u2028\b\t"
	r := wire.Failure("ORDER_BLOCKED")
	r.Reject.Message = untrusted
	r.Reject.Fix = []string{untrusted}
	r.Next = []string{untrusted}
	r.Links = wire.Links{View: untrusted, Rule: untrusted}
	d := exact("kind", option("finish", true, ids("kind", "finish")))
	d.Node.Options[0].Label = untrusted
	for _, resp := range []wire.Response{
		r, success(1, d), success(0, wire.RuleData{Entry: wire.Entry{Title: untrusted, Text: untrusted}}),
		success(1, wire.InboxData{Messages: []wire.Message{{Text: untrusted}}}),
		success(1, wire.PreviewData{Events: []wire.VisibleEvent{{Fields: wire.Fields{"note": untrusted}}}}),
	} {
		got := humanReport(t, resp)
		if strings.Contains(got, "\nForged") || !strings.Contains(got, "plain\\nForged") {
			t.Fatalf("extra terminal line %q", got)
		}
	}
}

func TestOneShotRuleSuggestion(t *testing.T) {
	r := wire.Failure("ORDER_BLOCKED")
	r.Reject.RuleRef = wire.Refs{"A-1:rules@second#9.2", demoRef}
	const cmd = "bge rule A-1 A-1:rules@second#9.2 --human"
	got := humanReport(t, r)
	containsAll(t, got, cmd)
	if strings.Count(got, "bge rule ") != 1 {
		t.Fatal("expected one primary citation command")
	}
	inv, code := Parse(strings.Fields(strings.TrimPrefix(cmd, "bge ")), nil)
	if code != "" || !inv.Human || inv.Request.Ref != r.Reject.RuleRef[0] || inv.Request.Game != "A-1" {
		t.Fatal("command did not round-trip")
	}
	var machine bytes.Buffer
	want, err := wire.Canonical(r)
	if err != nil || Write(&machine, r, false) != r.ExitCode() || !bytes.Equal(machine.Bytes(), append(want, '\n')) {
		t.Fatal("machine response changed")
	}
	r.Links.Rule = "existing link"
	if got := humanReport(t, r); !strings.Contains(got, r.Links.Rule) || strings.Contains(got, "bge rule ") {
		t.Fatal("rule link overridden")
	}
	r.Links.Rule = ""
	for _, bad := range []wire.Refs{nil, {"invalid", demoRef}, {"X:rules#1 --extra"}, {"X:rules#1\nnext"}, {"X:rules#1|other"}, {strings.Repeat("X", 97) + ":rules#1"}} {
		r.Reject.RuleRef = bad
		if strings.Contains(humanReport(t, r), "bge rule ") {
			t.Fatal("derived a command from an invalid primary reference")
		}
	}
}

func TestLocalHelp(t *testing.T) {
	top := help("")
	containsAll(t, top, "bge play", "bge operator --store demo-store -m m1 --game DEMO --human A", "second unbound shell", "[--config FILE]", "[--human SEAT]...", "[--agent SEAT]...", "[--ttl 8h]", "bge serve --replay", "Input for bge view --json-stdin")
	if strings.Index(top, "--game DEMO") > strings.Index(top, "--config") {
		t.Fatal("DEMO should work before setup flags are introduced")
	}
	serve := help("serve")
	containsAll(t, serve, "bge serve --store", "bge serve --replay")
	if strings.Contains(serve, "bge play") || strings.Contains(serve, "bge operator") {
		t.Fatal("serve help includes unrelated commands")
	}
	all := []string{top, playHelp}
	for _, c := range commands {
		all = append(all, help(c.name))
	}
	for _, body := range all {
		for _, line := range strings.Split(body, "\n") {
			if json.Valid([]byte(line)) {
				t.Errorf("standalone JSON in help %q", line)
			}
		}
	}
}

func TestHumanPilot(t *testing.T) {
	args := strings.Fields("pilot -m m1 -s A --human")
	inv, code := Parse(args, nil)
	if code != "" || !inv.Human || inv.Pilot == nil {
		t.Fatal("pilot --human")
	}
	if _, code = Parse(append(slices.Clone(args), "--human"), nil); code != "USAGE" {
		t.Fatal("duplicate --human")
	}
	for _, tc := range []struct {
		wake pilot.Wake
		exit int
		want string
	}{
		{pilot.Wake{Reason: "mechanical", Basis: "p@1", Suggestions: []string{"win"}}, 0, "win"},
		{pilot.Wake{Reason: "boundary", Stop: "random", Code: "CONFIRM_REQUIRED"}, 2, "random"},
		{pilot.Wake{Reason: "uncertified"}, 0, "Warning"},
		{pilot.Wake{Reason: "uncertain", Code: "NOT_YOURS", Basis: "private"}, 1, "OUTCOME_UNKNOWN"},
		{pilot.Wake{Reason: "takeover", Code: "NOT_YOURS", Suggestions: []string{"private"}}, 4, "NOT_YOURS"},
		{pilot.Wake{Reason: "cancelled"}, 1, "cancelled"},
	} {
		var out bytes.Buffer
		tc.wake.Fixes = []string{"private"}
		exit := WritePilotHuman(&out, pilot.Result{Count: 3, Wake: tc.wake})
		if exit != tc.exit || strings.Contains(out.String(), "private") || strings.ContainsAny(out.String(), "{}") {
			t.Fatalf("pilot exit %d, %q", exit, out.String())
		}
		containsAll(t, out.String(), tc.want)
	}
}
