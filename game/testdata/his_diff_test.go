package play

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/wire"
)

type comparison struct {
	t                                *testing.T
	original, derived                exec.Engine
	rules                            game.Provider[State]
	match                            string
	seats                            []string
	tape                             [][]game.Fact
	state                            State
	pages, rejections, facts, hidden int
}

func compareHIS(t *testing.T, first wire.Request, seed [32]byte) *comparison {
	t.Helper()
	p := hisRules(t)
	old := Factory()
	fresh := game.Bind(p, old.Versions, old.Privacy)
	open := func(f game.Factory) exec.Engine {
		e, err := f.Open(first.Match, *first.Config, seed)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	return &comparison{t: t, original: open(old), derived: open(fresh), rules: p, match: first.Match, seats: first.Config.Seats}
}

func (c *comparison) pair(r wire.Request) exec.Outcome {
	c.t.Helper()
	x, y := c.original.Prepare(r, nil), c.derived.Prepare(r, nil)
	slimEqual(c.t, r.Cmd, x.Result, y.Result)
	if x.Durable != y.Durable || (x.Step == nil) != (y.Step == nil) || (x.Publish == nil) != (y.Publish == nil) {
		c.t.Fatal("durability differs")
	}
	if x.Step != nil {
		if !bytes.Equal(x.Step.Facts, y.Step.Facts) {
			c.t.Fatal("raw facts differ")
		}
		slimEqual(c.t, "journal step", x.Step, y.Step)
		if x.Publish() == nil && y.Publish() == nil {
			a, e := c.original.Checkpoint()
			b, f := c.derived.Checkpoint()
			if e != nil || f != nil || !bytes.Equal(a, b) {
				c.t.Fatal("checkpoint differs")
			}
		} else {
			c.t.Fatal("failed publish")
		}
	}
	if !x.Result.OK {
		if x.Result.ExitCode() != wire.ExitRejected || len(x.Result.Reject.RuleRef) == 0 || x.Step != nil {
			c.t.Fatal("expected cited rejection", r.Cmd, x.Result.Reject)
		}
		c.rejections++
	} else if r.Cmd == "expand" {
		c.pages++
	}
	return x
}

func (c *comparison) probe(r wire.Request) {
	c.t.Helper()
	expand := wire.Request{V: 1, Cmd: "expand", Match: r.Match, Seat: r.Seat, Basis: r.Basis}
	preview := r
	preview.Cmd, preview.CommandID = "preview", ""
	reject := func(p wire.Path) {
		q := preview
		q.Action = &wire.Action{Kind: p[0].IDs[0], Path: p}
		if c.pair(q).Result.OK {
			c.t.Fatal("unoffered action passed")
		}
	}
	invalid := "invalid"
	for i, step := range r.Action.Path {
		expand.Path = r.Action.Path[:i]
		expand.Cursor = nil
		for {
			out := c.pair(expand)
			if !out.Result.OK {
				c.t.Fatal("valid prefix", i, out.Result.Reject)
			}
			expand.Cursor = out.Result.Data.(wire.ExpandData).Node.Cursor
			if expand.Cursor == nil {
				break
			}
		}
		expand.Cursor = &invalid
		if res := c.pair(expand).Result; res.OK || res.Reject.Code != "BAD_CURSOR" {
			c.t.Fatal("forged cursor")
		}
		if i > 0 {
			reject(expand.Path)
		}
		bad := pick(step.Name, "unoffered")
		if step.Number != nil {
			bad = number(step.Name, wire.MaxInt)
		}
		badPath := append(slices.Clone(expand.Path), bad)
		reject(badPath)
		expand.Path, expand.Cursor = badPath, nil
		if c.pair(expand).Result.OK {
			c.t.Fatal("expanded unoffered action")
		}
	}
	expand.Path = r.Action.Path
	if res := c.pair(expand).Result; res.OK || res.Reject.Code != "ACTION_COMPLETE" {
		c.t.Fatal("leaf did not close")
	}
	reject(append(slices.Clone(expand.Path), pick("extra", "x")))
	out := c.pair(preview)
	if !out.Result.OK {
		c.t.Fatal("preview", out.Result.Reject)
	}
	if r.Action.Kind == "response.play" {
		v := out.Result.Data.(wire.PreviewData)
		if v.Stop == nil || v.Stop.Reason != "hidden" || len(v.Events) > 0 {
			c.t.Fatal("hidden preview leak")
		}
		c.hidden++
	}
}

func (c *comparison) write(r wire.Request) {
	c.t.Helper()
	if r.Action != nil {
		c.probe(r)
	}
	out := c.pair(r)
	if out.Step == nil || !out.Result.OK {
		c.t.Fatal("failed write", out.Result.Reject)
	}
	var batch []game.Fact
	if err := json.Unmarshal(out.Step.Facts, &batch); err != nil {
		c.t.Fatal(err)
	}
	for _, f := range batch {
		bad := f
		bad.Body = append(slices.Clone(f.Body), ' ')
		if _, err := c.rules.Reduce(c.state, bad); err == nil {
			c.t.Fatal("accepted noncanonical body")
		}
		if f.Kind != "his_setup" {
			var b payload
			d := json.NewDecoder(bytes.NewReader(f.Body))
			d.UseNumber()
			if err := d.Decode(&b); err != nil {
				c.t.Fatal(err)
			}
			b.Instance++
			bad.Body, _ = wire.Canonical(b)
			if _, err := c.rules.Reduce(c.state, bad); err == nil {
				c.t.Fatal("accepted forged frame")
			}
		}
		s, err := c.rules.Reduce(c.state, f)
		if err != nil {
			c.t.Fatal(f.Kind, err)
		}
		c.state = s
		c.facts++
	}
	c.tape = append(c.tape, batch)
	for _, seat := range c.seats {
		if !c.pair(wire.Request{V: 1, Match: c.match, Cmd: "view", Seat: seat}).Result.OK {
			c.t.Fatal("view")
		}
	}
}

func TestSlimRulesTape(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/swarm/lanes/kernel/profile/inputs/his.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var seed [32]byte
	for i := range seed {
		seed[i] = 1
	}
	var c *comparison
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte{'\n'}) {
		r, err := wire.DecodeRequest(bytes.TrimSpace(line))
		if err != nil {
			t.Fatal(err)
		}
		if c == nil {
			c = compareHIS(t, r, seed)
		}
		c.write(r)
	}
	if len(c.tape) != 15 || c.state.Head.At != done {
		t.Fatal("short tape")
	}
	if err := game.CheckCodec(c.rules, c.seats, c.tape...); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d writes, %d facts, %d pages, %d cited rejections", len(c.tape), c.facts, c.pages, c.rejections)
}

// Sample the original provider only. Every prefix, rejection and write is
// then sent independently to both hosts, with the same basis and seed.
func (c *comparison) sample(rng *rand.Rand) wire.Request {
	seat := string(c.state.Head.Actor)
	v := c.pair(wire.Request{V: 1, Cmd: "view", Match: c.match, Seat: seat}).Result.Data.(wire.ViewData).View
	prompt := v.Prompts[0]
	q := wire.Request{V: 1, Match: c.match, Seat: seat, Basis: fmt.Sprintf("%s@%d", prompt.ID, prompt.Ver), Cmd: "expand"}
	for range 16 {
		out := c.original.Prepare(q, nil).Result
		if !out.OK {
			if out.Reject.Code != "ACTION_COMPLETE" {
				c.t.Fatal("sampling failed", out.Reject)
			}
			a := wire.Action{Kind: q.Path[0].IDs[0], Path: q.Path}
			return wire.Request{V: 1, Match: c.match, Seat: seat, Basis: q.Basis, Cmd: "commit", Action: &a, CommandID: fmt.Sprintf("sample_his_id_%04d", len(c.tape))}
		}
		node := out.Data.(wire.ExpandData).Node
		s := node.Slot
		switch s.Kind {
		case "int":
			q.Path = append(q.Path, number(s.Name, *s.Min+*s.Step*rng.Int64N((*s.Max-*s.Min) / *s.Step + 1)))
		case "subset":
			count := int(*s.Min + rng.Int64N(*s.Max-*s.Min+1))
			selected := rng.Perm(len(node.Options))[:count]
			slices.Sort(selected)
			var ids []string
			for _, j := range selected {
				ids = append(ids, node.Options[j].ID)
			}
			q.Path = append(q.Path, pick(s.Name, ids...))
		default:
			q.Path = node.Options[rng.IntN(len(node.Options))].Path
		}
	}
	c.t.Fatal("depth bound")
	return wire.Request{}
}

func TestSlimRulesSeeds(t *testing.T) {
	var writes, facts, pages, rejections, hidden int
	for seed := range 16 {
		cfg := ottomanOpening(bookScenario, 2)
		cfg.Variants["hiddenHands"] = true
		if seed%2 == 1 {
			cfg = wire.Config{Scenario: labScenario, Seats: []string{"hapsburg", "france", "papacy", "protestant"}}
		}
		first := wire.Request{V: 1, Cmd: "new", Game: "HIS", Config: &cfg, Seat: cfg.Seats[0], Match: "test", CommandID: "sample_his_id_0000"}
		c := compareHIS(t, first, [32]byte{byte(seed)})
		c.write(first)
		rng := rand.New(rand.NewPCG(42, uint64(seed)))
		for c.state.Head.At != done && len(c.tape) < 80 {
			c.write(c.sample(rng))
		}
		if c.state.Head.At != done {
			t.Fatal("did not finish", seed)
		}
		if seed == 0 {
			if err := game.CheckCodec(c.rules, c.seats, c.tape...); err != nil {
				t.Fatal(err)
			}
		}
		writes += len(c.tape)
		facts += c.facts
		pages += c.pages
		rejections += c.rejections
		hidden += c.hidden
	}
	if hidden == 0 {
		t.Fatal("no hidden response")
	}
	t.Logf("16 seeds, %d writes, %d facts, %d pages, %d cited rejections, %d hidden responses", writes, facts, pages, rejections, hidden)
}
