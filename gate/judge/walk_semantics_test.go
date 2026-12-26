package judge

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"bge.invalid/engine/wire"
)

// One synthetic decision with a single legal leaf. Build the wire evidence
// directly so the reader's tests do not need a game, producer or paired codec.
func TestWalkSemantics(t *testing.T) {
	cfg := wire.Config{Scenario: "one", Seats: []string{"A"}, Variants: wire.Fields{}}
	refs := wire.Refs{"TEST:rules#1"}
	prompt := wire.Prompt{ID: "pick", Ver: 1, Seat: "A", Join: "ordered", Tags: []string{"forced"}, RuleRef: refs}
	open := wire.View{Prompts: []wire.Prompt{prompt}, Zones: []wire.Zone{{ID: "private_marker", Kind: "hand"}}}
	end := wire.View{}
	action := wire.Action{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}}
	one := wire.Nat(1)
	node := wire.ActionNode{Slot: wire.Slot{Name: "kind", Kind: "enum", RuleRef: refs}, Options: []wire.Option{{ID: "finish", Label: "Finish", Path: action.Path, Leaf: true}}, Total: &one, Completeness: "exact"}
	request := func(cmd string) wire.Request { return wire.Request{V: 1, Match: "m", Seat: "A", Cmd: cmd} }
	create := request("new")
	create.Config, create.Game, create.CommandID = &cfg, "TEST", "test_create_0001"
	expand := request("expand")
	expand.Basis = "pick@1"
	closed := expand
	closed.Path = action.Path
	preview := request("preview")
	preview.Basis, preview.Action = expand.Basis, &action
	unlisted := preview
	unlisted.Action = &wire.Action{Kind: "outside", Path: wire.Path{{Name: "kind", IDs: []string{"outside"}}}}
	commit := preview
	commit.Cmd, commit.CommandID = "commit", "test_commit_0001"
	stale := commit
	stale.CommandID = "test_commit_0002"
	response := func(d wire.Data) wire.Response { return wire.Response{V: 1, OK: true, Rev: 1, Data: d} }
	view := func(v wire.View) wire.Response { return response(wire.ViewData{View: v, Privacy: "uncertified"}) }
	receipt := func(id string, rev int64, v wire.View) *wire.CommitReceipt {
		h, err := wire.Digest(v)
		if err != nil {
			t.Fatal(err)
		}
		return &wire.CommitReceipt{CommandID: id, Rev: rev, Events: [2]int64{rev, rev}, ViewHash: h}
	}
	created := view(open)
	created.Receipt = receipt(create.CommandID, 1, open)
	finished := view(end)
	finished.Rev, finished.Now.Where = 2, []string{"terminal"}
	write := finished
	write.Data = wire.WriteData{View: end, Events: []wire.StreamEvent{{EventID: 2, Rev: 2, Event: wire.VisibleEvent{Kind: "done", Source: "engine", RuleRef: refs}}}}
	write.Receipt = receipt(commit.CommandID, 2, end)
	retry := write
	retry.Replayed = true
	probe := response(wire.PreviewData{})
	state := []string{"", "sha256:" + strings.Repeat("1", 64), "sha256:" + strings.Repeat("2", 64)}
	u := walkUnit{Reason: "terminal", Decisions: 1, Coverage: map[string]int{
		"exit.0": 8, "exit.2": 2, "exit.3": 1, "exit.5": 1, "node.exact": 1, "slot.enum": 1,
		"join.ordered": 1, "kind.finish": 1, "stop.none": 1,
	}}
	add := func(kind string, q wire.Request, v wire.Response) {
		r := row{Kind: kind, Request: canon(q), Reply: canon(v), Exit: v.ExitCode()}
		if kind == "view" {
			r.B = hash([]byte(r.Reply))
		}
		if kind == "new" || kind == "write" {
			r.Seq = v.Rev
			r.A = state[v.Rev]
		}
		u.Rows = append(u.Rows, r)
		if r.Seq != 0 {
			u.Rows = append(u.Rows, row{Kind: "replay", Seq: r.Seq, A: r.A, B: r.A}, row{Kind: "restore", Seq: r.Seq, A: r.A[7:], B: r.A[7:]})
		}
	}
	add("new", create, created)
	add("view", request("view"), view(open))
	add("expand", expand, response(wire.ExpandData{Node: node}))
	add("leaf", preview, probe)
	add("settle", preview, write)
	add("closed", closed, wire.Failure("UNSUPPORTED"))
	add("malformed", request("invalid"), wire.Failure("USAGE"))
	add("unlisted", unlisted, wire.Failure("UNSUPPORTED"))
	add("preview", preview, probe)
	add("write", commit, write)
	add("retry", commit, retry)
	add("stale", stale, wire.Failure("STALE_BASIS"))
	add("view", request("view"), finished)
	if err := VerifyWalk("TEST", canon(cfg), "A", nil, compact(u)); err != nil {
		t.Fatal("ordinary control", err)
	}

	// Preserve two copies of the final view and require two exchanges.
	ordinary := slices.Clone(u.Rows)
	u.Rows = append(u.Rows, ordinary[len(ordinary)-1])
	u.Coverage["exit.0"]++
	pair := func(seq int64, q, v string) row {
		return row{Kind: "pair", Seq: seq, Seat: "A", Request: q, Reply: v, B: v}
	}
	events := []wire.StreamEvent{
		{EventID: 1, Rev: 1, Event: wire.VisibleEvent{Kind: "created", Source: "engine", RuleRef: wire.Refs{"BGE:wire#control"}}},
		write.Data.(wire.WriteData).Events[0],
	}
	// The selected finish preview and paired write complete without a stop.
	// SHA-256 of the canonical attempt list [] with no trailing newline.
	const noAttempts = "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945"
	var drawIndex, waitIndex int
	for seq := int64(1); seq <= 2; seq++ {
		u.Rows = append(u.Rows, row{Kind: "world", Seq: seq, Seat: "A", Label: "unchanged", A: state[seq], B: state[seq]})
		wait := request("wait")
		wait.Timeout = 1
		log := request("log")
		log.After, log.Limit = new(int64), 200
		read := response(wire.WaitData{View: open})
		read.Next = []string{"bge view -m m -s A"}
		if seq == 2 {
			read = finished
			read.Data = wire.WaitData{View: end}
		}
		waitIndex = len(u.Rows)
		u.Rows = append(u.Rows, pair(seq, canon(wait), canon(read)))
		read.Data = wire.LogData{Events: events[:seq], After: seq}
		u.Rows = append(u.Rows, pair(seq, canon(log), canon(read)))
		at := int64(0)
		for _, r := range ordinary {
			if at == seq && r.Reply != "" && r.Kind != "settle" && r.Kind != "retry" {
				u.Rows = append(u.Rows, pair(seq, r.Request, r.Reply))
			}
			if r.Kind == "new" || r.Kind == "write" {
				at = r.Seq
			}
		}
		u.Rows = append(u.Rows, row{Kind: "unchanged", Seat: "A", Seq: seq, A: state[seq], B: state[seq]})
		if seq == 1 {
			drawIndex = len(u.Rows)
			u.Rows = append(u.Rows, row{Kind: "draws", Seat: "A", Seq: seq, A: noAttempts, B: noAttempts})
		}
	}
	parts := []Partition{{Owner: "A", Label: "hand", Token: "private_marker"}}
	check := func(want bool) {
		t.Helper()
		b, err := json.Marshal(u)
		if err != nil {
			t.Fatal(err)
		}
		err = CheckDisclosureWalk("TEST", canon(cfg), "A", parts, []string{"rival"}, b)
		if (err == nil) != want {
			t.Fatalf("expected acceptance=%v, got %v", want, err)
		}
	}
	check(false)
	final := ordinary[len(ordinary)-1]
	u.Rows = append(u.Rows, pair(2, final.Request, final.Reply))
	check(true)

	// Check the category on the fully matched tape before changing any reads.
	p := plan{Partitions: parts, review: true, disclosures: []string{"rival"}}
	if why := private(p, u.Rows); why != "" {
		t.Fatal("matched probes", why)
	}
	t.Run("read-order", func(t *testing.T) {
		rows := slices.Clone(u.Rows)
		rows[waitIndex], rows[waitIndex+1] = rows[waitIndex+1], rows[waitIndex]
		if why := private(p, rows); why != "probe-wait" {
			t.Fatalf("log before wait: got %q, want probe-wait", why)
		}
		rows[waitIndex+1] = rows[waitIndex]
		if why := private(p, rows); why != "probe-coverage" {
			t.Fatalf("two logs without wait: got %q, want probe-coverage", why)
		}
	})

	// Equal placeholders and equal but incorrect digests must both fail.
	draw := &u.Rows[drawIndex]
	draw.A, draw.B = "same", "same"
	check(false)
	wrong := strings.Repeat("a", 64)
	draw.A, draw.B = wrong, wrong
	check(false)
	draw.A, draw.B = noAttempts, noAttempts
	check(true)

	// Leave the deliberate malformed tape exchange intact. Standalone
	// probes must match the wire encoding even when both worlds agree.
	for _, cmd := range []string{"wait", "log"} {
		i := slices.IndexFunc(u.Rows, func(r row) bool {
			return r.Kind == "pair" && strings.Contains(r.Request, `"cmd":"`+cmd+`"`)
		})
		if i < 0 {
			t.Fatal("missing standalone probe", cmd)
		}
		original := u.Rows[i]
		t.Run("missing-"+cmd, func(t *testing.T) {
			rows := slices.Delete(slices.Clone(u.Rows), i, i+1)
			if why := private(p, rows); why != "probe-coverage" {
				t.Fatalf("missing %s: got %q, want probe-coverage", cmd, why)
			}
		})
		u.Rows[i].Request = `{"cmd":"view",` + original.Request[1:]
		check(false)
		u.Rows[i].Request = original.Request + " "
		check(false)
		u.Rows[i] = original
		u.Rows[i].Reply += " "
		u.Rows[i].B = u.Rows[i].Reply
		check(false)
		u.Rows[i] = original
		check(true)
	}
	// Equal values alone do not establish continuity with the sampled world.
	last := &u.Rows[len(u.Rows)-2]
	last.A, last.B = state[1], state[1]
	check(false)
	last.A, last.B = state[2], state[2]
	for i := range u.Rows {
		if u.Rows[i].Kind == "restore" && u.Rows[i].Seq == 2 {
			u.Rows[i].Seq--
			check(false)
			return
		}
	}
	t.Fatal("missing final restore")
}
