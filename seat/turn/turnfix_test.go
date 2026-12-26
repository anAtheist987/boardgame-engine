package turn

import (
	"context"
	"strings"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/transport"
)

// Change just the projected data under test and keep the real seat binding.
func projected(t *testing.T, edit func(wire.Request, *wire.Response)) transport.Handler {
	h := setup(t, demo.Factory(), "A")["A"].delegate
	return func(ctx context.Context, q wire.Request) wire.Response {
		r := h(ctx, q)
		edit(q, &r)
		return r
	}
}

func TestZoneChanges(t *testing.T) {
	owner := "A"
	zones := []wire.Zone{{Kind: "fortified", ID: "vienna", Owner: &owner},
		{Kind: "space", ID: "pass"}, {Kind: "shield", ID: "private", Owner: &owner}}
	h := projected(t, func(q wire.Request, r *wire.Response) {
		if q.Cmd == "view" {
			d := r.Data.(wire.ViewData)
			d.View.Zones = zones
			r.Data = d
		}
	})
	cfg := ShellConfig{Match: "m1", Seat: "A", Dir: t.TempDir()}
	run := func(args ...string) string {
		var out strings.Builder
		if Shell(t.Context(), h, cfg, args, &out) != 0 || strings.Contains(out.String(), "shield private") {
			t.Fatal("bad zone reply")
		}
		return out.String()
	}
	has(t, run(), "fortified vienna of A", "space pass")
	if strings.Contains(run(), "vienna") || run("board", "VIENNA") != "fortified vienna of A\n" {
		t.Fatal("zone repeated or missing from board search")
	}
	owner = "B"
	has(t, run(), "fortified vienna of B")
	zones[0].Kind = "space"
	has(t, run(), "space vienna of B")
	cfg.Full = true
	has(t, run(), "space vienna of B", "space pass")
	cfg.Full = false
	zones = zones[1:]
	has(t, run(), "gone: space vienna of B")
}

func TestConfirmAction(t *testing.T) {
	changed := false
	h := projected(t, func(q wire.Request, r *wire.Response) {
		switch q.Cmd {
		case "expand":
			r.Data.(wire.ExpandData).Node.Options[0].Label = "end round"
		case "preview":
			if changed {
				r.Data = wire.PreviewData{Stop: &wire.Stop{Reason: "random", RuleRef: wire.Refs{"DEMO:rules#end"}}}
			}
		case "commit":
			t.Fatal("changed preview was written")
		}
	})
	dir := t.TempDir()
	ask(t, h, "A", dir, 0)
	out, _ := ask(t, h, "A", dir, 0, "show", "1")
	has(t, out, "1 -> finish (end round): ")
	changed = true
	out, _ = ask(t, h, "A", dir, 0, "do", "1")
	has(t, out, "1 -> finish (end round): then unknown (random)", "Not written.")
}

func TestMixedMenu(t *testing.T) {
	var s shell
	open := offered{Branch: &node{}}
	s.mem.Options = []offered{{}, open, open, {}, {}, {}, open}
	s.mem.Rest = []node{{}}
	s.instructions()
	has(t, s.out.String(), "Act: bge turn do N (1,4-6)", "Open: bge turn show N (2-3,7)", "bge turn more")
	s.out.Reset()
	s.mem.Options = []offered{open}
	s.instructions()
	if strings.Contains(s.out.String(), "turn do") {
		t.Fatal("offered to write a branch")
	}
}

func TestNumberPairs(t *testing.T) {
	var leaves []entry
	for n := int64(-1); n <= 4; n++ {
		leaves = append(leaves, entry{action: wire.Action{Kind: "move", Path: wire.Path{
			{Name: "kind", IDs: []string{"move"}}, {Name: "cavalry", Number: &n},
		}}})
	}
	for count, want := range map[int]string{
		1: "37 cavalry=-1",
		2: "37-38 cavalry: 37=-1, 38=0",
		3: "37-39 cavalry: 37=-1, 38=0, 39=1",
		6: "37-42 cavalry: 37=-1 ... 42=4",
	} {
		if got := span(37, 1, leaves[:count]); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestPlaceInHeadingAndRange(t *testing.T) {
	at := node{Path: wire.Path{{Name: "kind", IDs: []string{"move"}},
		{Name: "destination", IDs: []string{"option.2"}}}, Label: "Vienna"}
	at.Label = carryLabel(at.Path, at.Label, "Guard")
	at.Path = append(at.Path, wire.Step{Name: "group", IDs: []string{"guard"}})
	var leaves []entry
	for i := int64(0); i < 4; i++ {
		path := append(at.Path[:len(at.Path):len(at.Path)], wire.Step{Name: "count", Number: &i})
		leaves = append(leaves, entry{action: wire.Action{Kind: "move", Path: path}, label: at.Label})
	}
	var s shell
	s.heading(at)
	has(t, s.out.String(), "Vienna")
	has(t, span(1, len(at.Path), leaves), "Vienna", "1=0 ... 4=3")
	has(t, leaves[2].text(0), "move destination=option.2 group=guard count=2", "Vienna")
}

func TestEventKinds(t *testing.T) {
	events := []wire.VisibleEvent{{Kind: "created"}, {Kind: "response_passed"}, {Kind: "changed"},
		{Kind: "changed", Fields: wire.Fields{"cost": 2}}, {Kind: "ack"}}
	h := logProjection(t, &events)
	dir := t.TempDir()
	events = events[:1]
	ask(t, h, "A", dir, 0)
	events = events[:5]
	out, _ := ask(t, h, "A", dir, 0)
	has(t, out, "event 2: response_passed\n", "event 4: changed cost=2")
	if strings.Count(out, "event ") != 2 {
		t.Fatal("printed a bare transport notice")
	}
}

func logProjection(t *testing.T, events *[]wire.VisibleEvent) transport.Handler {
	return projected(t, func(q wire.Request, r *wire.Response) {
		if q.Cmd != "log" {
			return
		}
		page := wire.LogData{After: *q.After}
		for _, e := range (*events)[*q.After:] {
			page.After++
			page.Events = append(page.Events, wire.StreamEvent{EventID: page.After, Rev: r.Rev, Event: e})
			if int64(len(page.Events)) == q.Limit {
				break
			}
		}
		// Synthetic log IDs can exceed the demo host's own watermark.
		*r = wire.Response{V: wire.Version, OK: true, Rev: 1, Data: page}
	})
}

func TestFirstContact(t *testing.T) {
	events := make([]wire.VisibleEvent, 203)
	for i := range events {
		events[i].Kind = "moved"
	}
	events[201].Kind = "changed"
	dir := t.TempDir()
	h := logProjection(t, &events)
	out, _ := ask(t, h, "A", dir, 0)
	has(t, out, "event 198: moved\nevent 199: moved\nevent 200: moved\nevent 201: moved\nevent 203: moved\n")
	if strings.Count(out, "event ") != 5 {
		t.Fatal("first contact did not limit history")
	}
	for range 7 {
		events = append(events, wire.VisibleEvent{Kind: "passed"})
	}
	out, _ = ask(t, h, "A", dir, 0)
	if strings.Count(out, "event ") != 7 || strings.Contains(out, "moved") {
		t.Fatal("incremental read replayed or dropped events")
	}
}

func TestRuleRecall(t *testing.T) {
	refs := wire.Refs{"DEMO:rules#1"}
	h := projected(t, func(q wire.Request, r *wire.Response) {
		if q.Cmd == "view" {
			r.Data.(wire.ViewData).View.Prompts[0].RuleRef = refs
		}
	})
	dir := t.TempDir()
	run := func(args ...string) string {
		out, code := ask(t, h, "A", dir, 0, args...)
		if code != 0 {
			t.Fatal("lookup failed", code)
		}
		return out
	}
	has(t, run(), "rules R1: DEMO:rules#1")
	refs = wire.Refs{"DEMO:rules#2", "DEMO:rules#3"}
	const second = "rules R2: DEMO:rules#2 DEMO:rules#3"
	has(t, run(), second)
	has(t, run(), "rules R2\n")
	has(t, run("rules", "R2"), second)
	var out strings.Builder
	cfg := ShellConfig{Match: "m1", Seat: "A", Dir: dir, Full: true}
	if Shell(t.Context(), h, cfg, nil, &out) != 0 {
		t.Fatal("full failed")
	}
	has(t, out.String(), second)
	has(t, run("rules", "R1"), "rules R1: DEMO:rules#1")
	for _, id := range []string{"R0", "R01", "2", "RX", "R3", "R99999999999999999999"} {
		if out, code := ask(t, h, "A", dir, 0, "rules", id); code == 0 || strings.Contains(out, "DEMO:rules") {
			t.Error("accepted invalid or unknown alias", id)
		}
	}
}

func TestNotesReminderOnce(t *testing.T) {
	phase := "one"
	h := projected(t, func(q wire.Request, r *wire.Response) {
		if q.Cmd == "view" {
			r.Now.Where = []string{phase}
		}
	})
	dir := t.TempDir()
	out, _ := ask(t, h, "A", dir, 0)
	has(t, out, "Keep your plan")
	phase = "two"
	out, _ = ask(t, h, "A", dir, 0)
	has(t, out, "two")
	if strings.Contains(out, "no notes") {
		t.Fatal("reminded again in a new phase")
	}
	var full strings.Builder
	cfg := ShellConfig{Match: "m1", Seat: "A", Dir: dir, Full: true}
	if Shell(t.Context(), h, cfg, nil, &full) != 0 || strings.Contains(full.String(), "no notes") {
		t.Fatal("context reset repeated the reminder")
	}
	out, _ = ask(t, h, "A", dir, 0, "report")
	if out != "You have no notes.\n" {
		t.Fatal("explicit empty report should be short")
	}
}
