//go:build bge_test

// Package privacy records tagged differential observations. A partition
// names the owner, the label returned by the sampler and a marker planted
// by the title's factory in that partition.
package privacy

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/conformance"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/wire"
)

func Capture(a gate.Adapter, index int, n uint64, parts []evidence.Partition) evidence.Unit {
	return capture(a, index, n, parts, false)
}

// CaptureForReview preserves changed labels and every unchanged anchor for
// a separate disclosure judge. No observation here grants an exemption.
func CaptureForReview(a gate.Adapter, index int, n uint64, parts []evidence.Partition) evidence.Unit {
	return capture(a, index, n, parts, true)
}

func capture(a gate.Adapter, index int, n uint64, parts []evidence.Partition, review bool) evidence.Unit {
	if len(parts) == 0 {
		return evidence.Unit{Reason: "not-applicable"}
	}
	u, events := conformance.Capture(a, index, n)
	if len(events) == 0 {
		return u
	}
	cfg := a.Setups[index]
	match := events[0].Request.Match
	open := func() exec.Engine {
		f, err := a.Factory()
		if err != nil {
			return nil
		}
		e, _ := f.Open(match, cfg, play.Seed(n))
		return e
	}
	base := open()
	for i, e := range events {
		if e.Step == nil {
			continue
		}
		if base == nil || base.Replay(e.Request, e.Response, e.Step) != nil {
			u.Reason = "replay"
			return u
		}
		cp, err := base.Checkpoint()
		if err != nil {
			u.Reason = "checkpoint"
			return u
		}
		// Use the same read tape up to the next decision. Never advance the
		// sampled world through a disclosure or carry it into the next probe.
		end := i + 1
		for end < len(events) && events[end].Step == nil {
			end++
		}
		if end < len(events) {
			end++
		}
		for _, seat := range cfg.Seats {
			twin := open()
			if twin == nil || twin.Restore(cp, *e.Step) != nil {
				u.Reason = "clone"
				return u
			}
			seed := sha256.Sum256([]byte(fmt.Sprintf("sample-v1/%d/%d/%s", n, e.Step.Seq, seat)))
			sample, err := exec.TestResample(twin, seat, seed)
			if err != nil {
				u.Reason = "resample"
				if label := evidence.FaultLabel(twin, wire.Failure("PROVIDER_FAULT")); label != "" {
					u.Rows = append(u.Rows, evidence.Row{Kind: "world", Seat: seat, Seq: e.Step.Seq, Label: label})
				}
				return u
			}
			h, err := exec.TestStateHash(twin)
			world := evidence.Row{Kind: "world", Seat: seat, Seq: e.Step.Seq, A: e.Step.StateHash, B: h}
			if review {
				changed := len(sample.ChangedPartitions) > 0
				if err != nil || !sample.Resampled || sample.AlternativesExist != changed || sample.WitnessedChange != changed || changed != (world.A != world.B) {
					u.Reason = "resample"
					return u
				}
				world.Label = "unchanged"
				if changed {
					world.Label = "changed"
				}
			}
			u.Rows = append(u.Rows, world)
			if review {
				for _, label := range sample.ChangedPartitions {
					u.Rows = append(u.Rows, evidence.Row{Kind: "change", Seat: seat, Seq: e.Step.Seq, Label: label})
				}
			}
			for _, p := range parts {
				if p.Owner == seat || !slices.Contains(sample.ChangedPartitions, p.Label) {
					continue
				}
				x := wire.Request{V: 1, Cmd: "view", Match: match, Seat: p.Owner}
				first, second := base.Prepare(x, nil).Result, twin.Prepare(x, nil).Result
				if !first.OK || !second.OK {
					u.Rows = append(u.Rows, evidence.Row{Kind: "pair", Seat: seat, Seq: e.Step.Seq, Request: string(packet(x)), Reply: string(packet(first)), B: string(packet(second)), Label: pairFault(base, twin, first, second)})
					u.Reason = "witness"
					return u
				}
				before, after := evidence.Hash(packet(first)), evidence.Hash(packet(second))
				// A private placement can require a later log or disclosure.
				// Never claim an identical owner view as a witness.
				if !review || before != after {
					u.Rows = append(u.Rows, evidence.Row{Kind: "witness", Seq: e.Step.Seq, Seat: seat, Label: p.Label, A: before, B: after})
				}
			}
			pair := func(q wire.Request) wire.Response {
				left := base.Prepare(q, nil).Result
				right := twin.Prepare(q, nil).Result
				u.Rows = append(u.Rows, evidence.Row{Kind: "pair", Seat: seat, Seq: e.Step.Seq, Request: string(packet(q)), Reply: string(packet(left)), B: string(packet(right)), Label: pairFault(base, twin, left, right)})
				return left
			}
			pair(wire.Request{V: 1, Match: match, Seat: seat, Cmd: "wait", Timeout: 1})
			after := int64(0)
			for {
				v := pair(wire.Request{V: 1, Match: match, Seat: seat, Cmd: "log", Limit: 200, After: &after})
				data, ok := v.Data.(wire.LogData)
				if !ok || len(data.Events) < 200 {
					break
				}
				if data.After <= after {
					u.Reason = "log"
					return u
				}
				after = data.After
			}
			for _, f := range events[i+1 : end] {
				if f.Request.Seat != seat || f.Role == "retry" {
					continue
				}
				if f.Step == nil {
					pair(f.Request)
					continue
				}
				// Compare private draw stream digests on identical subsequent paths.
				alt := twin.Prepare(f.Request, nil)
				var proof struct{ Stops []wire.Stop }
				if json.Unmarshal(f.Step.Issued, &proof) != nil {
					u.Reason = "proof"
					return u
				}
				if len(proof.Stops) == 0 {
					u.Rows = append(u.Rows, evidence.Row{Kind: "pair", Seat: seat, Seq: e.Step.Seq, Request: string(packet(f.Request)), Reply: string(packet(f.Response)), B: string(packet(alt.Result))})
				}
				r := evidence.Row{Kind: "draws", Seat: seat, Seq: e.Step.Seq, A: evidence.Hash(f.Step.Random), Label: evidence.FaultLabel(twin, alt.Result)}
				if alt.Step != nil {
					r.B = evidence.Hash(alt.Step.Random)
				}
				u.Rows = append(u.Rows, r)
			}
			final, _ := exec.TestStateHash(twin)
			u.Rows = append(u.Rows, evidence.Row{Kind: "unchanged", Seat: seat, Seq: e.Step.Seq, A: h, B: final})
		}
	}
	return u
}

func pairFault(base, twin exec.Engine, left, right wire.Response) string {
	if label := evidence.FaultLabel(base, left); label != "" {
		return label
	}
	return evidence.FaultLabel(twin, right)
}

func packet(v any) []byte { b, _ := wire.Canonical(v); return b }
