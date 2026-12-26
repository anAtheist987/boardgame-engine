package client

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"bge.invalid/engine/unstable/client/messages"
	"bge.invalid/engine/unstable/lookup"
	"bge.invalid/engine/wire"
)

func pinnedCommand(t *testing.T, lang, command string) Output {
	t.Helper()
	args := strings.Fields(strings.TrimPrefix(command, "bge "))
	o, args, ok := Options(append(args, "--lang", lang), io.Discard)
	inv, code := o.Parse(args, nil)
	if !ok || code != "" || inv.Contents || inv.Help != "" || inv.Request.Cmd == "" || inv.Request.IsWrite() {
		t.Fatalf("expected a seat read for %q", command)
	}
	o.Request = inv.Request
	return o
}

// Both fixtures live entirely in memory. The same snapshot answers the
// original request and every copied command, with no installed book path.
func pinnedReader(t *testing.T, game string) func(wire.Request) wire.Response {
	t.Helper()
	pin := "demo-index-v1"
	if game == "BGE" {
		protocol, err := lookup.Open("", "BGE", "")
		if err != nil {
			t.Fatal(err)
		}
		pin = protocol.Pin()
	}
	book, err := lookup.Open("", game, pin)
	if err != nil {
		t.Fatal(err)
	}
	return func(q wire.Request) wire.Response {
		if q.Cmd != "rule" || !strings.EqualFold(q.Game, game) || book.Pin() != pin {
			t.Fatal("read left the pinned book")
		}
		var data wire.Data
		var reject *wire.Reject
		if q.Grep != nil {
			data, reject = book.Grep(*q.Grep, q.Regex)
		} else {
			data, reject = book.Rule(q.Ref)
		}
		if reject != nil {
			r := wire.Failure(reject.Code)
			r.Reject = reject
			return r
		}
		return wire.Response{V: wire.Version, OK: true, Data: data}
	}
}

func TestPinnedHints(t *testing.T) {
	for _, game := range []string{"DEMO", "BGE"} {
		for _, lang := range []string{"en", "zh"} {
			for _, mode := range []string{"--human", "--details", "--json", ""} {
				for _, tc := range []struct {
					name, args, key string
					exit            int
				}{
					{"reference", game + ":rules#2", "UNKNOWN_REF.rule_not_found", wire.ExitRejected},
					{"untrusted", "absent;echo", "UNKNOWN_REF.rule_not_found", wire.ExitRejected},
					{"literal", "--grep=absent;echo", "EMPTY.rule_grep", wire.ExitOK},
					{"regex", "--regex --grep=absent.*", "EMPTY.rule_grep", wire.ExitOK},
					{"invalid", "--regex --grep=[absent", "USAGE.bad_grep_regex", wire.ExitUsage},
				} {
					t.Run(game+"/"+lang+"/"+tc.name+"/pipe"+mode, func(t *testing.T) {
						o := pinnedCommand(t, lang, "bge rule "+game+" "+tc.args+" "+mode)
						checkPinnedHint(t, o, tc.key, tc.exit)
					})
				}
			}
		}
	}
}

func checkPinnedHint(t *testing.T, o Output, key string, wantExit int) {
	game := o.Request.Game
	read := pinnedReader(t, game)
	var reply wire.Response
	var out bytes.Buffer
	exit := o.sendSeat(&out, func(q wire.Request) wire.Response {
		reply = read(q)
		return reply
	})
	if exit != wantExit || strings.Contains(out.String(), "absent") || strings.Contains(out.String(), ":rules#2") {
		t.Fatal("wrong exit or echoed query")
	}
	step := "bge rule BGE --grep="
	if game == "DEMO" {
		step = "bge rule DEMO --grep Finish"
	}
	if o.Human && o.Plain {
		step = strings.Replace(step, "DEMO", "demo", 1) + " --human"
	}
	if o.Human {
		what := messages.Lookup(o.Lang, key, map[string]string{"game": game}).What
		if !strings.Contains(out.String(), what) || strings.Count(out.String(), "bge ") != 1 || !strings.HasSuffix(out.String(), step+"\n") {
			t.Fatalf("expected localized guidance ending in %q", step)
		}
	} else {
		// Only opt-in JSON rejections gain a fix. Empty search results
		// are successful packets even with --json.
		if reply.Reject != nil {
			if len(reply.Reject.Fix) != 0 {
				t.Fatal("mutated original rejection")
			}
			if o.JSON {
				e := *reply.Reject
				e.Fix = []string{step}
				reply.Reject = &e
			}
		}
		want, err := wire.Canonical(reply)
		if err != nil || !bytes.Equal(out.Bytes(), append(want, '\n')) {
			t.Fatal("unexpected machine bytes")
		}
		if !o.JSON || reply.OK {
			return
		}
	}

	search := pinnedCommand(t, o.Lang, step)
	hits, ok := read(search.Request).Data.(wire.GrepData)
	if !ok || len(hits.Hits) == 0 || search.Human != (o.Human && o.Plain) {
		t.Fatal("copied search failed")
	}
	if search.Human {
		out.Reset()
		first := hits.Hits[0].Ref
		link := "bge rule " + strings.ToLower(game) + " " + first + " --human"
		if search.sendSeat(&out, read) != 0 || !strings.HasSuffix(out.String(), link+"\n") {
			t.Fatal("missing first match")
		}
		entry := read(pinnedCommand(t, o.Lang, link).Request)
		if !entry.OK || entry.Data.(wire.RuleData).Entry.Ref != first {
			t.Fatal("first match did not open")
		}
	}
}

func TestPinnedHintsPublicControl(t *testing.T) {
	o := pinnedCommand(t, "en", "bge rule DEMO DEMO:rules#2 --human")
	read := pinnedReader(t, "DEMO")
	var out bytes.Buffer
	o.sendSeat(&out, read)
	out.Reset()
	// Rendering the same rejection outside Send must retain both public
	// steps. The first opens local contents and cannot go through a seat.
	o.Write(&out, read(o.Request), "")
	if !strings.HasSuffix(out.String(), "  bge rule demo --human\n  bge rule demo --grep Finish --human\n") {
		t.Fatal("changed public recovery")
	}
	for _, args := range []string{"rule DEMO", "rule demo --human"} {
		if inv, code := o.Parse(strings.Fields(args), nil); code != "" || !inv.Contents {
			t.Fatal("expected public contents")
		}
	}
}

func TestPinnedHintsPacket(t *testing.T) {
	const packet = `{"v":1,"cmd":"rule","game":"BGE","ref":"absent\n--human; echo"}`
	o, args, ok := Options([]string{"rule", "--json-stdin"}, io.Discard)
	inv, code := o.Parse(args, strings.NewReader(packet))
	if !ok || code != "" || o.Human || o.JSON {
		t.Fatal("expected unmodified packet mode")
	}
	o.Request = inv.Request
	checkPinnedHint(t, o, "UNKNOWN_REF.rule_not_found", wire.ExitRejected)
}

type pinnedCatalog struct{ Catalog }

func (pinnedCatalog) Message(string, string, map[string]string) (messages.Text, bool) {
	return messages.Text{What: "Custom", Next: []string{"bge rule DEMO 1"}}, true
}

func TestPinnedHintsPreserveFixes(t *testing.T) {
	for _, mode := range []string{"--human", "--json"} {
		o := pinnedCommand(t, "zh", "bge rule DEMO DEMO:rules#2 "+mode)
		for _, custom := range []bool{false, true} {
			r := wire.Failure("UNKNOWN_REF")
			if custom {
				o.Catalog = pinnedCatalog{}
			} else {
				r.Reject.Fix = []string{"bge rule DEMO 1", `bge rule DEMO --grep "two words"`}
			}
			var seat, public bytes.Buffer
			o.Write(&public, r, "")
			o.sendSeat(&seat, func(wire.Request) wire.Response { return r })
			if !bytes.Equal(seat.Bytes(), public.Bytes()) || !strings.Contains(seat.String(), "bge rule DEMO 1") {
				t.Fatal("overwrote supplied steps")
			}
		}
	}
}

func TestPinnedHintsNoBook(t *testing.T) {
	for _, mode := range []string{"--human", "--json"} {
		o := pinnedCommand(t, "en", "rule BGE missing "+mode)
		var out bytes.Buffer
		exit := o.sendSeat(&out, func(wire.Request) wire.Response { return wire.Failure("RULES_PINNED") })
		if exit != wire.ExitInternal || strings.Contains(out.String(), "bge rule") {
			t.Fatal("unavailable edition offered a lookup")
		}
		for _, tc := range []struct{ args, code, step string }{
			{"rule unknown missing", "UNSUPPORTED", "bge rule --help"},
			{"why -m m1 -s A --ref DEMO:rules#2", "UNKNOWN_REF", "bge view -m m1 -s A --details"},
			{"why -m m1 -s A --event 9", "UNKNOWN_REF", "bge log -m m1 -s A --human"},
		} {
			o := pinnedCommand(t, "zh", tc.args+" "+mode)
			var out bytes.Buffer
			o.sendSeat(&out, func(wire.Request) wire.Response { return wire.Failure(tc.code) })
			if strings.Contains(out.String(), "DEMO") || !strings.Contains(out.String(), tc.step) {
				t.Fatal("wrong recovery without a known book")
			}
			if tc.code == "UNSUPPORTED" {
				if inv, code := o.Parse([]string{"rule", "--help"}, nil); code != "" || inv.Help == "" {
					t.Fatal("expected local help")
				}
			} else if q := pinnedCommand(t, "zh", tc.step).Request; q.Match != "m1" || q.Seat != "A" {
				t.Fatal("lost seat identity")
			}
		}
	}
	for _, bad := range []string{"", "--human", "x;echo", "x\nnext", "x --grep"} {
		o := pinnedCommand(t, "en", "rule DEMO missing --human")
		if _, code := o.Parse([]string{"rule", bad, "missing", "--human"}, nil); code == "" {
			t.Fatal("unexpectedly accepted invalid game")
		}
		o.Request.Game = bad
		var out bytes.Buffer
		o.sendSeat(&out, func(wire.Request) wire.Response { return wire.Failure("UNKNOWN_REF") })
		if strings.Count(out.String(), "bge rule ") != 1 || !strings.HasSuffix(out.String(), "bge rule --help\n") {
			t.Fatal("unsafe game in command")
		}
	}
}
