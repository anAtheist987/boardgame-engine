package client

import (
	"bytes"
	"context"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/transport"
)

const demoRef = "DEMO:rules#1"

func num(n int64) *int64 { return &n }

func prompt(id string) wire.Prompt {
	return wire.Prompt{ID: id, Ver: 1, Seat: "A", Join: "ordered", Tags: []string{"forced"}, RuleRef: wire.Refs{demoRef}}
}

func success(rev int64, data wire.Data) wire.Response {
	return wire.Response{V: 1, Rev: rev, OK: true, Data: data, Now: wire.Now{Where: []string{"play"}}}
}

func position(rev int64, prompts ...wire.Prompt) wire.Response {
	return success(rev, wire.ViewData{View: wire.View{Prompts: prompts}, Privacy: "certified"})
}

func ended(rev int64) wire.Response {
	r := position(rev)
	r.Now.Where = []string{"terminal"}
	return r
}

func ids(name string, values ...string) wire.Step { return wire.Step{Name: name, IDs: values} }

func option(id string, leaf bool, path ...wire.Step) wire.Option {
	return wire.Option{ID: id, Label: "Pick " + id, Leaf: leaf, Path: path}
}

func exact(name string, options ...wire.Option) wire.ExpandData {
	return wire.ExpandData{Node: wire.ActionNode{
		Slot:         wire.Slot{Name: name, Kind: "enum", RuleRef: wire.Refs{demoRef}},
		Completeness: "exact", Total: num(int64(len(options))), Options: options,
	}}
}

func event() wire.VisibleEvent {
	return wire.VisibleEvent{Kind: "ended", Source: "engine", RuleRef: wire.Refs{demoRef}, Fields: wire.Fields{"score": int64(7)}}
}

func written(req wire.Request, rev int64) wire.Response {
	d := wire.WriteData{Events: []wire.StreamEvent{{EventID: rev, Rev: rev, Event: event()}}}
	hash, _ := wire.Digest(d.View)
	r := ended(rev)
	r.Data = d
	r.Receipt = &wire.CommitReceipt{CommandID: req.CommandID, Rev: rev, Events: [2]int64{rev, rev}, ViewHash: hash}
	return r
}

func demo(_ context.Context, req wire.Request) wire.Response {
	switch req.Cmd {
	case "view":
		return position(1, prompt("p1"))
	case "expand":
		return success(1, exact("kind", option("Finish", true, ids("kind", "finish"))))
	case "preview":
		return success(1, wire.PreviewData{Events: []wire.VisibleEvent{event()}})
	case "commit":
		return written(req, 2)
	}
	return wire.Failure("UNSUPPORTED")
}

// Run a line-by-line transcript against a bound test double. Validate the
// request independently with the wire decoder before the handler sees it.
func transcript(t *testing.T, input, want string, exit int, h transport.Handler) string {
	t.Helper()
	var calls []string
	var out bytes.Buffer
	got := play(context.Background(), "m1", "A", strings.NewReader(input), &out, func(ctx context.Context, req wire.Request) wire.Response {
		calls = append(calls, req.Cmd)
		raw, err := wire.Canonical(req)
		_, decodeErr := wire.DecodeRequest(raw)
		if err != nil || decodeErr != nil || req.Cmd != "rule" && (req.Match != "m1" || req.Seat != "A") {
			t.Fatalf("invalid or unbound %s", req.Cmd)
		}
		if len(calls) > len(strings.Fields(want)) {
			t.Fatalf("unexpected call %s after %v", req.Cmd, calls[:len(calls)-1])
		}
		return h(ctx, req)
	})
	if got != exit || !slices.Equal(calls, strings.Fields(want)) {
		t.Fatalf("got exit %d, calls %v\n%s", got, calls, out.String())
	}
	return out.String()
}

func containsAll(t *testing.T, out string, pieces ...string) {
	t.Helper()
	for _, p := range pieces {
		if !strings.Contains(out, p) {
			t.Errorf("missing %q in %q", p, out)
		}
	}
}

func TestPlayDemo(t *testing.T) {
	out := transcript(t, "1\r\ny\r\n", "view expand preview commit", 0, demo)
	containsAll(t, out, "1. Prompt p1@1", "1. Pick Finish", "kind=[finish]", "Preview", "score=7", "Nothing has been submitted", "undo unavailable", "Confirm", "Receipt", "terminal")
	for _, suffix := range []string{"", "y", "y extra\n", "Y\n", "\n", "n\ny\n", "cancel\ny\n", "b\ny\n", "q\ny\n"} {
		transcript(t, "1\n"+suffix, "view expand preview", 0, demo)
	}
	transcript(t, "0\n-1\n01\n99\ny\nfinish\nq\n", "view expand", 0, demo)
}

func TestPlayRulesAndRejections(t *testing.T) {
	var refs []string
	previews := 0
	out := transcript(t, "r\n2\nr\n1\nr\n1\nr\nr\ny\n",
		"view rule expand rule preview rule preview rule rule commit", 0,
		func(ctx context.Context, req wire.Request) wire.Response {
			switch req.Cmd {
			case "view":
				return position(1, prompt("a"), prompt("b"))
			case "expand":
				if req.Basis != "b@1" {
					t.Fatal("wrong prompt")
				}
				d := exact("kind", option("Finish", true, ids("kind", "finish")))
				d.Node.Slot.RuleRef = wire.Refs{"X:rules#2"}
				return success(1, d)
			case "rule":
				game, _, _ := strings.Cut(req.Ref, ":")
				if req.Game != game || req.Seat != "" || req.Match != "" {
					t.Fatal("rule must use the cited game")
				}
				refs = append(refs, req.Ref)
				if len(refs) == 4 {
					return wire.Failure("UNKNOWN_REF")
				}
				return success(0, wire.RuleData{Entry: wire.Entry{Ref: req.Ref, Text: "Public rule."}})
			case "preview":
				previews++
				if previews == 1 {
					return wire.Failure("ORDER_BLOCKED")
				}
				return success(1, wire.PreviewData{Irreversible: true, Events: []wire.VisibleEvent{event()},
					Stop: &wire.Stop{Reason: "hidden", RuleRef: wire.Refs{"X:rules#3"}}})
			}
			return demo(ctx, req)
		})
	if !slices.Equal(refs, []string{demoRef, "X:rules#2", "BGE:wire#policy", "X:rules#3", "X:rules#3"}) {
		t.Fatal(refs)
	}
	containsAll(t, out, "Public rule.", "ORDER_BLOCKED", "UNKNOWN_REF", "cannot be undone", "hidden", "score=7", "r rule")
	if strings.Contains(out, "bge rule ") {
		t.Fatal("play should offer its own rule key")
	}
}

func TestPlayActiveOptionsAndRuleHints(t *testing.T) {
	out := transcript(t, "1\nq\n", "view expand preview", 0, func(ctx context.Context, req wire.Request) wire.Response {
		if req.Cmd == "view" {
			return success(1, wire.ViewData{View: wire.View{Prompts: []wire.Prompt{prompt("p1")}}, Privacy: "certified", Controls: []wire.Control{{Kind: "undo", Basis: "ctl.undo@1"}}})
		}
		return demo(ctx, req)
	})
	containsAll(t, out, "2. Control undo", "Opened prompt p1@1", "Choose an option below", "Press b", "1. Pick Finish")
	if strings.Index(out, "Opened prompt") < strings.Index(out, "2. Control") || strings.Index(out, "Opened prompt") > strings.Index(out, "1. Pick Finish") {
		t.Fatal("missing separation between the menu and active options")
	}
	out = transcript(t, "r\nq\n", "view", 0, func(context.Context, wire.Request) wire.Response { return position(1) })
	if strings.Contains(out, "r rule") || !strings.Contains(out, "r REF rule") {
		t.Fatal("waiting without a citation requires an explicit reference")
	}
}

func TestPlayPagedRangeAndSubset(t *testing.T) {
	move := ids("kind", "move")
	at := ids("at", "west")
	amount := wire.Step{Name: "amount", Number: num(-2)}
	want := wire.Path{move, at, amount, ids("team", "z", "m")}
	cursor := "opaque"
	subset := wire.ExpandData{Node: wire.ActionNode{Completeness: "ranged",
		Slot: wire.Slot{Name: "team", Kind: "subset", RuleRef: wire.Refs{demoRef}, Min: num(0), Max: num(2)}}}
	for _, id := range []string{"z", "a", "m"} {
		subset.Node.Options = append(subset.Node.Options, option(id, false, move, at, amount, ids("team", id)))
	}
	out := transcript(t, "1\np\nb\nn\n1\n-1\n10\n-2\n1,1\n3,0\n1 2 3\n1,,2\n3, 1\ny\n",
		"view expand expand expand expand expand preview expand preview commit", 0,
		func(ctx context.Context, req wire.Request) wire.Response {
			switch req.Cmd {
			case "expand":
				switch len(req.Path) {
				case 0:
					return success(1, exact("kind", option("move", false, move)))
				case 1:
					if !reflect.DeepEqual(req.Path, want[:1]) {
						t.Fatal("page changed prefix")
					}
					n := exact("at", option("east", false, move, ids("at", "east")))
					n.Node.Completeness, n.Node.Cursor, n.Node.Total = "paged", &cursor, num(2)
					if req.Cursor != nil {
						if *req.Cursor != cursor {
							t.Fatal("wrong cursor")
						}
						n.Node.Cursor = nil
						n.Node.Options[0] = option("west", false, move, at)
					}
					return success(1, n)
				case 2:
					return success(1, wire.ExpandData{Node: wire.ActionNode{Completeness: "ranged",
						Slot: wire.Slot{Name: "amount", Kind: "int", RuleRef: wire.Refs{demoRef}, Min: num(-4), Max: num(4), Step: num(2)}}})
				case 3:
					return success(1, subset)
				}
			case "preview", "commit":
				if reflect.DeepEqual(req.Action.Path, want[:3]) && req.Cmd == "preview" {
					return wire.Failure("UNSUPPORTED")
				}
				if req.Action.Kind != "move" || !reflect.DeepEqual(req.Action.Path, want) {
					t.Fatalf("wrong path on %s", req.Cmd)
				}
			}
			return demo(ctx, req)
		})
	containsAll(t, out, "Page 1  |  p next page", "Page 2  |  last page", "at=[west]", "step 2", "team=[z, m]")
	if strings.Count(out, "Enter an integer from -4 to 4, step 2.") != 3 || strings.Count(out, "Select 0..2 distinct option numbers") != 5 {
		t.Fatal("invalid entries should repeat only the current slot instructions")
	}
	if strings.Contains(out, cursor) {
		t.Error("interactive output disclosed the opaque page token")
	}
	step, ok := ranged(subset.Node, "none")
	if !ok || step.IDs == nil || len(step.IDs) != 0 {
		t.Fatal("empty subset must remain a typed ID step")
	}
	containsAll(t, out, "Enter none")
	subset.Node.Slot.Min = num(1)
	if _, ok := ranged(subset.Node, "none"); ok || strings.Contains(humanReport(t, success(1, subset)), "none") {
		t.Fatal("none offered or accepted for a positive minimum")
	}
}

func TestPlayWriteVerbs(t *testing.T) {
	for _, tc := range []struct {
		kind, control, verb string
		tail                wire.Path
	}{
		{"draft.add", "", "draft", wire.Path{ids("itemId", "row"), ids("unit", "blue")}},
		{"draft.remove", "", "draft", wire.Path{ids("itemId", "row")}},
		{"draft.seal", "", "draft", nil},
		{"amend", "amend", "commit", wire.Path{ids("reason", "typo"), ids("patch", "spelling")}},
		{"undo", "undo", "undo", wire.Path{{Name: "to", Number: num(1)}}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			input := "1\ny\n"
			b := "p1@1"
			if tc.control != "" {
				input = tc.control + "\n" + input
				b = "ctl." + tc.control + "@2"
			}
			path := append(wire.Path{ids("kind", tc.kind)}, tc.tail...)
			transcript(t, input, "view expand preview "+tc.verb, 0, func(ctx context.Context, req wire.Request) wire.Response {
				if req.Cmd != "view" && req.Basis != b {
					t.Fatal("wrong basis")
				}
				switch req.Cmd {
				case "view":
					if tc.control != "" {
						return success(2, wire.ViewData{Privacy: "certified", Controls: []wire.Control{{Kind: tc.control, Basis: b}}})
					}
					return position(2, prompt("p1"))
				case "expand":
					return success(2, exact("kind", option("flattened", true, path...)))
				case "undo":
					if req.Action != nil || req.To == nil || *req.To != 1 {
						t.Fatal("undo must send only the previewed target")
					}
				default:
					if req.Action == nil || req.Action.Kind != tc.kind || !reflect.DeepEqual(req.Action.Path, path) {
						t.Fatal("changed replacement path")
					}
					if req.Cmd == "preview" {
						return success(2, wire.PreviewData{})
					}
				}
				return written(req, 3)
			})
		})
	}
}

func TestPlayRecovery(t *testing.T) {
	var first []byte
	confirmed := false
	h := func(ctx context.Context, req wire.Request) wire.Response {
		if confirmed && req.Cmd == "view" {
			return ended(3)
		}
		if req.IsWrite() {
			packet, _ := wire.Canonical(req)
			if first == nil {
				first = packet
				req.Action.Path[0].IDs[0] = "changed"
				return wire.Failure("OUTCOME_UNKNOWN")
			}
			if !bytes.Equal(first, packet) {
				t.Fatal("retry changed the request")
			}
			r := written(req, 2)
			r.Replayed, confirmed = true, true
			return r
		}
		return demo(ctx, req)
	}
	out := transcript(t, "1\ny\nv\n1\ny\ncancel\nretry\n", "view expand preview commit commit view", 0, h)
	containsAll(t, out, "OUTCOME_UNKNOWN", "may already be committed", "exact same request", "q discards the in-memory retry", "replayed", "revision 3", "terminal")
	for _, tail := range []string{"", "retry", "q\n"} {
		first, confirmed = nil, false
		unresolved := transcript(t, "1\ny\n"+tail, "view expand preview commit", 1, h)
		containsAll(t, unresolved, "retry request is lost", "check view and log")
	}
}

func TestPlayStaleAndWaiting(t *testing.T) {
	views := 0
	out := transcript(t, "1\ny\ny\nl\nl\nwhy 1\nw 0\nw 60001\nw 12\nv\n", "view expand preview commit view log log why wait view view", 0,
		func(ctx context.Context, req wire.Request) wire.Response {
			switch req.Cmd {
			case "view":
				views++
				switch views {
				case 1:
					shared := prompt("p1")
					shared.RuleRef = wire.Refs{"EX:rules#1"}
					return position(1, shared)
				case 2, 3:
					r := position(3)
					r.Now.WaitingOn = []string{"B"}
					return r
				case 4:
					return ended(4)
				}
			case "commit":
				return wire.Failure("STALE_BASIS")
			case "wait":
				if *req.After != 3 || req.Timeout != 12000 {
					t.Fatal("wrong wait watermark")
				}
				return success(3, wire.WaitData{TimedOut: true})
			case "log":
				if *req.After == 0 {
					return success(3, wire.LogData{After: 1, Events: []wire.StreamEvent{{EventID: 1, Rev: 1, Event: event()}}})
				}
				if *req.After != 1 {
					t.Fatal("wrong log watermark")
				}
				return success(3, wire.LogData{After: 1})
			case "why":
				if req.EventID != 1 {
					t.Fatal("wrong event")
				}
				return success(3, wire.WhyData{RuleRef: wire.Refs{demoRef}})
			}
			return demo(ctx, req)
		})
	containsAll(t, out, "STALE_BASIS", "Clearing your selection", "Waiting up to 12 seconds", "#1 rev 1", "No update arrived before the timeout", "terminal")
}

func TestStalePreviewDiscardsSelection(t *testing.T) {
	rev := int64(1)
	out := transcript(t, "1\ny\nr\n1\ny\n", "view expand preview view expand rule preview commit", 0,
		func(ctx context.Context, req wire.Request) wire.Response {
			p := prompt("p1")
			p.Ver = rev
			switch req.Cmd {
			case "view":
				return position(rev, p)
			case "rule":
				if req.Ref != "BGE:wire#basis" {
					t.Fatal("lost stale citation")
				}
				return wire.Failure("UNKNOWN_REF")
			}
			if req.Basis != basis(p) {
				t.Fatal("used superseded basis")
			}
			if req.Cmd == "preview" && rev == 1 {
				rev++
				return wire.Failure("STALE_BASIS")
			}
			if req.Cmd == "commit" {
				return written(req, 3)
			}
			r := demo(ctx, req)
			r.Rev = rev
			return r
		})
	containsAll(t, out, "STALE_BASIS", "p1@2", "Receipt")
}

func TestTerminalWithUndo(t *testing.T) {
	restored := false
	out := transcript(t, "1\n1\ny\nq\n", "view expand preview undo view expand", 0, func(ctx context.Context, req wire.Request) wire.Response {
		switch req.Cmd {
		case "view":
			if restored {
				return position(3, prompt("p2"))
			}
			r := ended(2)
			r.Data = wire.ViewData{Privacy: "certified", Controls: []wire.Control{{Kind: "undo", Basis: "ctl.undo@2"}}}
			return r
		case "expand":
			if restored {
				return success(3, exact("kind", option("finish", true, ids("kind", "finish"))))
			}
			return success(2, exact("kind", option("undo.1", true, ids("kind", "undo"), wire.Step{Name: "to", Number: num(1)})))
		case "preview":
			return success(2, wire.PreviewData{})
		case "undo":
			restored = true
			r := written(req, 3)
			r.Now.Where = []string{"play"}
			return r
		}
		return wire.Failure("INTERNAL")
	})
	containsAll(t, out, "terminal", "Control undo", "p2@1")
}

func TestPlayRefusesForeignAndMalformed(t *testing.T) {
	foreign := prompt("foreign")
	foreign.Seat = "B"
	cross := position(1, prompt("p1"), foreign)
	cross.Next = []string{"private-canary"}
	out := transcript(t, "1\ny\n", "view", 4, func(context.Context, wire.Request) wire.Response { return cross })
	if strings.Contains(out, "private-canary") || strings.Contains(out, "foreign") {
		t.Fatal("foreign view displayed")
	}
	for _, p := range []wire.Path{
		nil, {ids("kind", "undo"), {Name: "to", Number: num(1)}}, {ids("kind", "amend")},
		{ids("kind", "draft.publish")}, {ids("kind", "draft.remove")}, {ids("kind", "draft.seal"), ids("itemId", "extra")},
		{ids("kind", "finish", "two")}, {ids("other", "finish")},
	} {
		transcript(t, "1\ny\n", "view expand", 1, func(ctx context.Context, req wire.Request) wire.Response {
			if req.Cmd == "expand" {
				return success(1, exact("kind", option("bad", true, p...)))
			}
			return demo(ctx, req)
		})
	}
}

type onRead func([]byte) (int, error)

func (f onRead) Read(p []byte) (int, error) { return f(p) }

func TestPlayCancellationAtConfirmation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	defer writer.Close()
	defer reader.Close()
	reached := make(chan struct{})
	blocked := onRead(func(p []byte) (int, error) {
		close(reached)
		return reader.Read(p)
	})
	done := make(chan int, 1)
	go func() {
		done <- play(ctx, "m1", "A", io.MultiReader(strings.NewReader("1\n"), blocked), io.Discard, func(ctx context.Context, req wire.Request) wire.Response {
			if req.IsWrite() {
				t.Error("cancelled play wrote")
			}
			return demo(ctx, req)
		})
	}()
	select {
	case <-reached:
	case <-time.After(3 * time.Second):
		t.Fatal("confirmation read never reached")
	}
	cancel()
	select {
	case exit := <-done:
		if exit != wire.ExitInternal {
			t.Fatalf("cancelled exit %d", exit)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation blocked on input")
	}
}

func TestPlayPinsOriginalBinding(t *testing.T) {
	t.Chdir(t.TempDir())
	ln, err := transport.Listen("")
	if err != nil {
		t.Fatal("cannot start local test relay")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- transport.Serve(ctx, ln, demo) }()
	t.Setenv("BGE_ENDPOINT", ln.Addr().String())
	// Simulate a different binding becoming current before confirmation.
	switchBinding := onRead(func([]byte) (int, error) {
		t.Setenv("BGE_ENDPOINT", "invalid")
		return 0, io.EOF
	})
	var out bytes.Buffer
	in := io.MultiReader(strings.NewReader("1\n"), switchBinding, strings.NewReader("y\n"))
	if exit := Play(ctx, []string{"-m=m1", "-s", "A"}, in, &out); exit != 0 {
		t.Fatalf("exit %d, %s", exit, out.String())
	}
	containsAll(t, out.String(), "Receipt", "terminal")
	cancel()
	if err := <-stopped; err != nil {
		t.Fatal("relay did not stop cleanly")
	}
}

func TestPlayLocalValidation(t *testing.T) {
	t.Setenv("BGE_ENDPOINT", "invalid")
	var out bytes.Buffer
	if exit := Play(t.Context(), []string{"--help"}, nil, &out); exit != 0 {
		t.Fatal(exit)
	}
	containsAll(t, out.String(), "bge play", "r [REF]", "y to confirm", "retry")
	for _, args := range []string{"", "-m m1", "-s A", "-m m1 -s A -s B", "-m m1 -s .B", "-m m1 -s A --action file", "-m m1 -s A --json-stdin"} {
		if exit := Play(t.Context(), strings.Fields(args), nil, io.Discard); exit != wire.ExitUsage {
			t.Errorf("accepted %q", args)
		}
	}
	if exit := Play(t.Context(), strings.Fields("-m m1 -s A"), nil, io.Discard); exit != wire.ExitNotYours {
		t.Fatal(exit)
	}
}

func TestPlayerKeys(t *testing.T) {
	for _, lang := range []string{"zh", "en"} {
		o := Output{Lang: lang, Plain: true, Human: true}
		var out bytes.Buffer
		s := session{ctx: t.Context(), match: "m1", seat: "A", out: &out, output: o, call: func(ctx context.Context, r wire.Request) wire.Response {
			if r.Cmd == "commit" || r.Cmd == "wait" {
				t.Fatalf("unexpected %s", r.Cmd)
			}
			return demo(ctx, r)
		}}
		if code := s.run(strings.NewReader("?\n+\ni\n1\n?\nw\n取消\ny\nq\n")); code != 0 || s.pending != nil || len(s.trail) != 0 {
			t.Fatal(code, out.String())
		}
		text := out.String()
		containsAll(t, text, o.line("PLAY.solo"), o.line("HELP.confirm_now"), o.line("HELP.controls"), o.line("HELP.pages"), o.line("TURN.self_owner"), o.line("TURN.number"))
		for _, bad := range []string{"席位 A", "A 席位", "seat A", "毫秒", " ms", "w 1000"} {
			if strings.Contains(text, bad) {
				t.Fatal(text)
			}
		}
		var b page
		o.options(&b, wire.ActionNode{Cursor: new(string)}, 1)
		containsAll(t, b.String(), o.line("TURN.next_page"), "p")
		for _, more := range []bool{false, true} {
			for _, state := range []session{{output: o}, {output: o, pending: &confirmation{}}, {output: o, gameOver: true}, {output: o, uncertain: true}, s} {
				help := state.keyHelp(more)
				if lines := strings.Count(help, "\n"); lines < 1 || lines > 8 {
					t.Fatal(help)
				}
			}
		}
	}
}

func TestWaitSeconds(t *testing.T) {
	var waits []int64
	text := transcript(t, "w\nw 1.25\nw 0.001\nw 60\nw 60.001\nw 1ms\nw .\nw 0.0009\nq\n", "view wait view wait view wait view wait view", 0,
		func(_ context.Context, r wire.Request) wire.Response {
			if r.Cmd == "wait" {
				waits = append(waits, r.Timeout)
				return success(1, wire.WaitData{TimedOut: true})
			}
			resp := position(1)
			resp.Now.WaitingOn = []string{"B"}
			return resp
		})
	if !slices.Equal(waits, []int64{1500, 1250, 1, 60000}) || strings.Contains(text, " ms") || strings.Contains(text, "w 1000") {
		t.Fatal(waits, text)
	}
	containsAll(t, text, "1.5 seconds", "1.25 seconds", "60 seconds")
}
