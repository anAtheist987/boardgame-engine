// Package conformance records wire probes and independent recovery observations.
package conformance

import (
	"encoding/json"
	"slices"
	"strings"

	"bge.invalid/engine/game"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/wire"
)

// Codec optionally observes raw Provider bytes before the executor normalizes
// JSON. Wrap at binding time for titles that expose the typed provider.
// No state or raw checkpoint is written to evidence.
type Codec[S any] struct {
	game.Provider[S]
	Record func(evidence.Row)
}

func (c Codec[S]) Encode(s S) ([]byte, error) {
	raw, err := c.Provider.Encode(s)
	if err != nil {
		return nil, err
	}
	canon, e := wire.CanonicalJSON(raw)
	row := evidence.Row{Kind: "encode", A: evidence.Hash(raw)}
	if e == nil {
		row.B = evidence.Hash(canon)
	}
	c.Record(row)
	row.Kind = "decode"
	row.B = ""
	if decoded, e := c.Provider.Decode(slices.Clone(raw)); e == nil {
		if b, e := c.Provider.Encode(decoded); e == nil {
			row.B = evidence.Hash(b)
		}
	}
	c.Record(row)
	return raw, nil
}

// Capture keeps private steps in memory for crash and differential forks.
func Capture(a gate.Adapter, index int, n uint64) (evidence.Unit, []play.Event) {
	var events []play.Event
	result := play.Run(a, index, n, play.Options{Audit: true, Observe: func(e play.Event) { events = append(events, e) }})
	u := evidence.Unit{Reason: result.Reason, Decisions: result.Decisions, Coverage: result.Coverage}
	if len(events) == 0 {
		return u, nil
	}
	c := a.Setups[index]
	match := events[0].Request.Match
	open := func() exec.Engine {
		factory, err := a.Factory()
		if err != nil {
			return nil
		}
		e, err := factory.Open(match, c, play.Seed(n))
		if err != nil {
			return nil
		}
		return e
	}
	fold := open()
	for _, e := range events {
		q, _ := wire.Canonical(e.Request)
		v, _ := wire.Canonical(e.Response)
		r := evidence.Row{Kind: e.Role, Request: string(q), Reply: string(v), Exit: e.Response.ExitCode(), Label: e.FaultLabel()}
		if e.Step != nil {
			r.Seq = e.Step.Seq
			r.A = e.Step.StateHash
			var proof struct{ Stops []wire.Stop }
			var draws []struct{ Accepted bool }
			if json.Unmarshal(e.Step.Issued, &proof) != nil || json.Unmarshal(e.Step.Random, &draws) != nil {
				u.Reason = "step"
			}
			for _, d := range draws {
				if d.Accepted {
					r.Draws++
				}
			}
			for _, b := range proof.Stops {
				if b.Reason == "random" {
					r.Draws--
				}
			}
			if len(proof.Stops) > 0 {
				r.Label = proof.Stops[0].Reason
			}
		}
		if e.Role == "view" && fold != nil {
			response := fold.Prepare(e.Request, nil).Result
			if label := evidence.FaultLabel(fold, response); label != "" {
				r.Label = label
			}
			b, _ := wire.Canonical(response)
			r.B = evidence.Hash(b)
		}
		u.Rows = append(u.Rows, r)
		// Exercise settlement on every listed leaf, even when the policy
		// selects another branch. Discard proposals without publishing.
		if fold != nil && (e.Role == "leaf" || e.Role == "sample") && e.Response.OK {
			write := e.Request
			write.Cmd = "commit"
			write.CommandID = "gate_fork_000001"
			switch {
			case write.Action.Kind == "undo":
				write.Cmd = "undo"
				write.To = write.Action.Path[1].Number
				write.Action = nil
			case strings.HasPrefix(write.Action.Kind, "draft."):
				write.Cmd = "draft"
			}
			proposal := fold.Prepare(write, nil)
			b, _ := wire.Canonical(proposal.Result)
			u.Rows = append(u.Rows, evidence.Row{Kind: "settle", Request: string(q), Reply: string(b), Exit: proposal.Result.ExitCode(), Label: evidence.FaultLabel(fold, proposal.Result)})
		}
		if e.Step == nil {
			continue
		}
		row := evidence.Row{Kind: "replay", Seq: r.Seq, A: r.A}
		if fold == nil || fold.Replay(e.Request, e.Response, e.Step) != nil {
			u.Rows = append(u.Rows, row)
			fold = nil
			continue
		}
		// Replay verifies the supplied hash, every projection, draw and prompt.
		// Also read back the resulting frontier, independently of the step.
		cp, err := fold.Checkpoint()
		var snapshot struct{ Head json.RawMessage }
		if err == nil && json.Unmarshal(cp, &snapshot) == nil {
			row.B, _ = wire.Digest(struct {
				Versions any
				Head     json.RawMessage
			}{fold.Pins(), snapshot.Head})
		}
		u.Rows = append(u.Rows, row)
		restore := open()
		row = evidence.Row{Kind: "restore", Seq: r.Seq, A: evidence.Hash(cp)}
		if restore != nil && restore.Restore(cp, *e.Step) == nil {
			if b, err := restore.Checkpoint(); err == nil {
				row.B = evidence.Hash(b)
			}
		}
		u.Rows = append(u.Rows, row)
	}
	return u, events
}
