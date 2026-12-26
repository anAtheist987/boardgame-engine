package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/kernel/wire"
)

var refs = wire.Refs{"DEMO:rules#1"}

func ok(rev int64, d wire.Data) wire.Response {
	return wire.Response{V: 1, OK: true, Rev: rev, Data: d, Now: wire.Now{Where: []string{"play"}}}
}

func prompt(ver int64, tags ...string) wire.Prompt {
	return wire.Prompt{ID: "p", Ver: ver, Seat: "A", Join: "ordered", Tags: tags, RuleRef: refs}
}

func view(rev int64, prompts ...wire.Prompt) wire.Response {
	return ok(rev, wire.ViewData{View: wire.View{Prompts: prompts}, Privacy: "certified"})
}

func leaf(kind string) wire.ActionNode {
	one := int64(1)
	path := wire.Path{{Name: "kind", IDs: []string{kind}}}
	if kind == "draft.add" || kind == "draft.remove" {
		path = append(path, wire.Step{Name: "itemId", IDs: []string{"privateRow"}})
	}
	return wire.ActionNode{
		Slot:         wire.Slot{Name: "kind", Kind: "enum", RuleRef: refs},
		Options:      []wire.Option{{ID: "opt1", Label: "privateLabel", Leaf: true, Path: path}},
		Completeness: "exact", Total: &one,
	}
}

func live() wire.StatusData {
	return wire.StatusData{Delegated: true, Policy: wire.Policy{Level: "L1", Enabled: true}}
}

func written(req wire.Request, rev int64) wire.Response {
	event := wire.StreamEvent{EventID: 45, Rev: rev, Event: wire.VisibleEvent{
		Kind: "done", Source: "engine", Fields: wire.Fields{"text": "privateEvent"}, RuleRef: refs,
	}}
	d := wire.WriteData{Events: []wire.StreamEvent{event}}
	hash, _ := wire.Digest(d.View)
	r := ok(rev, d)
	r.Receipt = &wire.CommitReceipt{CommandID: req.CommandID, Rev: rev, Events: [2]int64{45, 45}, ViewHash: hash}
	return r
}

// One synchronous delegate double. An unexpected extra command fails the test.
type exchange struct {
	cmd   string
	reply func(wire.Request) wire.Response
}

func give(cmd string, r wire.Response) exchange {
	return exchange{cmd, func(wire.Request) wire.Response { return r }}
}

func forced(kind string) []exchange {
	return []exchange{
		give("view", view(7, prompt(3, "forced"))),
		give("expand", ok(7, wire.ExpandData{Node: leaf(kind)})),
		give("preview", ok(7, wire.PreviewData{})),
		give("table", ok(7, live())),
	}
}

type record struct {
	calls []wire.Request
	wakes []Wake
	rows  []Attempt
}

func (rec *record) run(t *testing.T, cfg Config, steps ...exchange) Result {
	t.Helper()
	cfg.Match, cfg.Seat = "m1", "A"
	cfg.Wake = func(w Wake) { rec.wakes = append(rec.wakes, w) }
	cfg.Telemetry = func(a Attempt) { rec.rows = append(rec.rows, a) }
	result := Run(t.Context(), func(_ context.Context, req wire.Request) wire.Response {
		if len(steps) == 0 || steps[0].cmd != req.Cmd {
			t.Fatalf("unexpected %s at call %d", req.Cmd, len(rec.calls)+1)
		}
		b, err := wire.Canonical(req)
		if err != nil {
			t.Fatal(err)
		}
		copy, err := wire.DecodeRequest(b)
		if err != nil || req.Match != "m1" || req.Seat != "A" || req.Cmd == "table" && req.Op != "status" {
			t.Fatalf("invalid or unbound %s", req.Cmd)
		}
		if req.Cmd == "expand" && (req.Path == nil || len(req.Path) != 0 || req.Cursor != nil) {
			t.Fatal("expected expansion from root")
		}
		rec.calls = append(rec.calls, copy)
		step := steps[0]
		steps = steps[1:]
		return step.reply(req)
	}, cfg)
	if len(steps) > 0 {
		t.Fatalf("missed %s, reason %s", steps[0].cmd, result.Reason)
	}
	return result
}

func TestWriteExactlyPreviewedLeaf(t *testing.T) {
	for _, kind := range []string{"finish", "draft.add", "draft.remove", "draft.seal"} {
		t.Run(kind, func(t *testing.T) {
			cmd := "commit"
			if strings.HasPrefix(kind, "draft.") {
				cmd = "draft"
			}
			steps := forced(kind)
			steps = append(steps, exchange{cmd, func(req wire.Request) wire.Response {
				return written(req, 8)
			}})
			rec := record{}
			got := rec.run(t, Config{}, steps...)
			if got.Reason != "limit" || got.Count != 1 || got.Pending != nil || len(rec.wakes) != 0 {
				t.Fatal(got.Reason)
			}
			preview, write := rec.calls[2], rec.calls[4]
			for _, i := range []int{1, 2, 4} {
				if rec.calls[i].Basis != "p@3" {
					t.Fatal("wrong basis")
				}
			}
			a, _ := wire.Canonical(preview.Action)
			b, _ := wire.Canonical(write.Action)
			if !bytes.Equal(a, b) || write.Action.Kind != kind || !wire.ValidCommandID(write.CommandID) {
				t.Fatal("action changed")
			}
			if len(rec.rows) != 1 {
				t.Fatal("missing attempt")
			}
			row := rec.rows[0]
			if row.Tier != "T0" || row.Rev != 7 || *row.OptionsCount != 1 || *row.CommandID != write.CommandID || !slices.Equal(row.Chosen, []string{"opt1"}) || row.Outcome != "confirmed" {
				t.Fatal("wrong telemetry")
			}
			assertPrivate(t, rec.rows)
		})
	}
}

func assertPrivate(t *testing.T, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil || bytes.Contains(b, []byte("private")) {
		t.Fatal("unsafe telemetry or output")
	}
}

func TestNoChoosingAcrossPromptsOrTags(t *testing.T) {
	foreign := prompt(3, "forced")
	foreign.Seat = "B"
	other := prompt(3, "forced")
	other.ID = "p2"
	for _, tc := range []struct {
		name    string
		prompts []wire.Prompt
	}{
		{"strategic", []wire.Prompt{prompt(3, "strategic")}},
		{"operational", []wire.Prompt{prompt(3, "operational")}},
		{"mixed", []wire.Prompt{prompt(3, "mechanical", "strategic")}},
		{"conflict", []wire.Prompt{prompt(3, "forced", "mechanical")}},
		{"empty", []wire.Prompt{prompt(3)}},
		{"multiple", []wire.Prompt{prompt(3, "forced"), other}},
		{"foreign", []wire.Prompt{foreign}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := record{}
			got := rec.run(t, Config{}, give("view", view(7, tc.prompts...)))
			if got.Count != 0 || len(rec.wakes) != 1 || len(rec.rows) != 1 {
				t.Fatal(got.Reason)
			}
		})
	}
	rec := record{}
	got := rec.run(t, Config{}, give("view", view(7, prompt(3, "mechanical"))), forced("finish")[1])
	if got.Reason != "mechanical" || len(rec.wakes) != 1 || !slices.Equal(rec.wakes[0].Suggestions, []string{"opt1"}) || got.Basis != "p@3" {
		t.Fatal("expected a proposal only")
	}
	assertPrivate(t, rec.wakes)
}

func TestIncompleteAndInvalidLeaves(t *testing.T) {
	for name, change := range map[string]func(*wire.ActionNode){
		"paged":     func(n *wire.ActionNode) { n.Completeness = "paged" },
		"ranged":    func(n *wire.ActionNode) { n.Completeness = "ranged" },
		"cursor":    func(n *wire.ActionNode) { c := "next"; n.Cursor = &c },
		"unknown":   func(n *wire.ActionNode) { n.Total = nil },
		"bad count": func(n *wire.ActionNode) { *n.Total = 2 },
		"empty":     func(n *wire.ActionNode) { n.Options = nil; *n.Total = 0 },
		"two": func(n *wire.ActionNode) {
			o := n.Options[0]
			o.ID = "opt2"
			n.Options = append(n.Options, o)
			*n.Total = 2
		},
		"prefix":    func(n *wire.ActionNode) { n.Options[0].Leaf = false },
		"no path":   func(n *wire.ActionNode) { n.Options[0].Path = nil },
		"bad kind":  func(n *wire.ActionNode) { n.Options[0].Path[0].Name = "space" },
		"undo":      func(n *wire.ActionNode) { *n = leaf("undo") },
		"amend":     func(n *wire.ActionNode) { *n = leaf("amend") },
		"bad draft": func(n *wire.ActionNode) { *n = leaf("draft.invalid") },
	} {
		t.Run(name, func(t *testing.T) {
			node := leaf("finish")
			change(&node)
			rec := record{}
			got := rec.run(t, Config{}, forced("finish")[0], give("expand", ok(7, wire.ExpandData{Node: node})))
			if got.Count != 0 || len(rec.wakes) != 1 {
				t.Fatal(got.Reason)
			}
		})
	}
}

func TestBoundariesAndAdmission(t *testing.T) {
	for _, stop := range []string{"hidden", "random", "other-seat", ""} {
		d := wire.PreviewData{Irreversible: true}
		if stop != "" {
			d.Stop = &wire.Stop{Reason: stop, RuleRef: refs}
		}
		rec := record{}
		steps := forced("finish")[:3]
		steps[2] = give("preview", ok(7, d))
		got := rec.run(t, Config{}, steps...)
		if got.Reason != "boundary" || got.Stop != stop || len(rec.wakes) != 1 {
			t.Fatalf("stop %q", stop)
		}
	}
	for name, change := range map[string]func(*wire.StatusData){
		"revoked":  func(d *wire.StatusData) { d.Delegated = false },
		"lease":    func(d *wire.StatusData) { d.LeaseMs = 1 },
		"disabled": func(d *wire.StatusData) { d.Policy.Enabled = false },
		"L2":       func(d *wire.StatusData) { d.Policy.Level = "L2" },
		"override": func(d *wire.StatusData) { d.Policy.Overrides = map[string]string{"play": "L2"} },
		"unknown":  func(d *wire.StatusData) { d.Policy.Level = "other" },
	} {
		t.Run(name, func(t *testing.T) {
			d := live()
			change(&d)
			steps := forced("finish")
			steps[3] = give("table", ok(7, d))
			rec := record{}
			got := rec.run(t, Config{}, steps...)
			if got.Code == "" || len(rec.wakes) != 1 || got.Count != 0 {
				t.Fatal("missing handoff")
			}
		})
	}
}

// The client entry point also works across real wire framing, including
// several decisions sharing one already-bound stream.
func TestBoundStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	left, right := net.Pipe()
	client := transport.NewClient(left)
	done := make(chan error, 1)
	go func() {
		rev := int64(7)
		done <- transport.ServeConn(ctx, right, func(_ context.Context, req wire.Request) wire.Response {
			switch req.Cmd {
			case "view":
				if rev == 9 {
					r := view(rev)
					r.Now.Where = []string{"terminal"}
					return r
				}
				r := view(rev, prompt(rev, "forced"))
				r.Now.Where = []string{"play", "subphase"}
				return r
			case "expand":
				return ok(rev, wire.ExpandData{Node: leaf("finish")})
			case "preview":
				return ok(rev, wire.PreviewData{})
			case "table":
				d := live()
				d.Policy.Level = "L2"
				d.Policy.Overrides = map[string]string{"play": "L0"}
				return ok(rev, d)
			case "commit":
				rev++
				r := written(req, rev)
				r.Receipt.Events = [2]int64{rev, rev}
				r.Data.(wire.WriteData).Events[0].EventID = rev
				return r
			}
			return wire.Failure("USAGE")
		})
	}()
	got := Run(ctx, client.Call, Config{Match: "m1", Seat: "A", Count: 3})
	client.Close()
	if err := <-done; err != nil || got.Reason != "terminal" || got.Count != 2 {
		t.Fatalf("stream returned %s after %d writes, error %v", got.Reason, got.Count, err)
	}
}

func TestHostVetoNeverRetriesOrExecutesFixes(t *testing.T) {
	for _, code := range []string{"ORDER_BLOCKED", "CONFIRM_REQUIRED", "NOT_YOURS", "LEASE_HELD", "ID_REUSE", "STORE_FAULT"} {
		r := wire.Failure(code)
		r.Reject.Message = "privateMessage"
		r.Reject.Fix = []string{"privateFix1", "privateFix2", "privateFix3"}
		rec := record{}
		got := rec.run(t, Config{Count: 4}, append(forced("finish"), give("commit", r))...)
		if got.Code != code || len(rec.wakes) != 1 || got.Count != 0 || len(got.Fixes) > 2 || *rec.rows[0].Rejected != code {
			t.Fatal(code)
		}
		if code == "ORDER_BLOCKED" && len(got.Fixes) != 2 {
			t.Fatal("lost two fixes")
		}
		if got.Reason == "takeover" && len(got.Fixes) != 0 {
			t.Fatal("leaked on revocation")
		}
		assertPrivate(t, rec.rows)
	}
}
