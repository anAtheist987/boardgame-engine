package judge

import (
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/wire"
)

func canon(v any) string                     { b, _ := wire.Canonical(v); return string(b) }
func same(a, b any) bool                     { return canon(a) == canon(b) }
func failure(reason string) (string, string) { return "fail", reason }
func evaluate(p plan, m meta, rows []row) (string, string) {
	if p.Gate == "privacy" && len(p.Partitions) == 0 {
		if m.Reason == "not-applicable" && len(rows) == 0 {
			return "not-applicable", "no-partitions"
		}
		if !tagged(p.Producer.Tags) && m.Reason == "unavailable" {
			return "unavailable", "bge_test"
		}
		return failure("partitions")
	}
	if p.Gate == "privacy" {
		if reason := private(p, rows); reason != "" {
			return failure(reason)
		}
	}
	var preview wire.PreviewData
	var action *wire.Action
	var last wire.Request
	var reply wire.Response
	var seats []string
	var tape []wire.Request
	var seq int64
	states := map[int64]string{}
	terminal := map[string]bool{}
	counts := map[string]int{}
	coverage := map[string]int{}
	joins := map[[2]string]string{}
	crashes := map[string]bool{}
	tree := newTree()
	var pending *row
	for i := range rows {
		r := rows[i]
		counts[r.Kind]++
		if pending != nil {
			if r.Kind != "settle" || r.Request != pending.Request {
				return failure("settlement-missing")
			}
			v, err := wire.DecodeResponse([]byte(r.Reply))
			if r.Exit == 1 {
				return failure("preview-prefix")
			}
			data, ok := v.Data.(wire.WriteData)
			if err != nil || !ok || !v.OK || r.Exit != 0 || v.Replayed || canon(v) != r.Reply {
				return failure("offered-rejected")
			}
			probe, _ := wire.DecodeResponse([]byte(pending.Reply))
			if !prefix(probe.Data.(wire.PreviewData), data) {
				return failure("preview-prefix")
			}
			pending = nil
			continue
		}
		switch r.Kind {
		case "encode", "decode", "restore", "replay":
			if r.A == "" || r.A != r.B || r.Kind == "replay" && r.A != states[r.Seq] {
				return failure(r.Kind)
			}
			continue
		case "change":
			if !p.review {
				return failure("scope")
			}
			continue
		case "world", "witness", "pair", "draws", "unchanged":
			if p.Gate != "privacy" {
				return failure("scope")
			}
			continue
		case "unavailable":
			if p.Gate != "invariants" || tagged(p.Producer.Tags) || r.Label != "crash" {
				return failure("scope")
			}
			continue
		case "crash":
			if p.Gate != "invariants" || !tagged(p.Producer.Tags) || r.Exit != 86 || r.A == "" || r.A != r.B || r.A != states[2] || crashes[r.Label] {
				return failure("crash")
			}
			var target row
			for _, orig := range rows {
				if orig.Seq == 2 && (orig.Kind == "write" || orig.Kind == "script") {
					target = orig
					break
				}
			}
			got, err := wire.DecodeResponse([]byte(r.Reply))
			if err != nil || got.Replayed != (r.Label != "append") || target.Request != r.Request {
				return failure("crash-retry")
			}
			got.Replayed = false
			if canon(got) != target.Reply {
				return failure("crash-bytes")
			}
			crashes[r.Label] = true
			continue
		}
		q, err := wire.DecodeRequest([]byte(r.Request))
		if r.Kind == "malformed" {
			if err == nil {
				return failure("malformed")
			}
		} else if err != nil || canon(q) != r.Request || len(r.Request) > wire.MaxRequestBytes {
			return failure("request")
		}
		v, err := wire.DecodeResponse([]byte(r.Reply))
		if err != nil || canon(v) != r.Reply || v.ExitCode() != r.Exit {
			return failure("envelope")
		}
		coverage["exit."+strconv.Itoa(r.Exit)]++
		if v.OK && !guidanceFits(v) {
			return failure("guidance")
		}
		if v.Replayed != (r.Kind == "retry") {
			return failure("retry")
		}
		if v.OK && ((v.Receipt != nil) != q.IsWrite() || v.Receipt != nil && v.Receipt.CommandID != q.CommandID) {
			return failure("receipt")
		}
		if r.Exit == 1 {
			if r.Kind == "write" {
				return failure("preview-prefix")
			}
			if q.Cmd == "preview" {
				return failure("preview-boundary")
			}
			return failure("provider")
		}
		switch r.Kind {
		case "new":
			if q.Cmd != "new" || q.Game != p.Pins.Game || !v.OK || canon(q.Config) != p.Configs[m.Setup] || seq != 0 {
				return failure("setup")
			}
			seats = q.Config.Seats
			creator := p.Creators[m.Setup]
			if creator == "" {
				creator = seats[0]
			}
			if q.Seat != creator {
				return failure("creator")
			}
			tape = append(tape, q)
		case "view":
			d, ok := v.Data.(wire.ViewData)
			if !ok || q.Cmd != "view" || !slices.Contains(seats, q.Seat) || r.B != hash([]byte(r.Reply)) {
				return failure("replay-view")
			}
			if !slices.Equal(v.Now.Where, []string{"terminal"}) {
				terminal[q.Seat] = false
			} else {
				terminal[q.Seat] = len(d.View.Prompts) == 0
			}
			for _, pr := range d.View.Prompts {
				if pr.Seat != q.Seat {
					return failure("authority")
				}
				tree.offer(q.Seat, kernel.Basis(pr))
				joins[[2]string{q.Seat, kernel.Basis(pr)}] = pr.Join
			}
			for _, ctl := range d.Controls {
				if ctl.Kind == "undo" {
					tree.offer(q.Seat, ctl.Basis)
					joins[[2]string{q.Seat, ctl.Basis}] = "control"
				}
			}
		case "expand", "repeat", "cursor", "leaf", "closed", "range", "sample":
			if reason := tree.check(r.Kind, q, v); reason != "" {
				return failure(reason)
			}
			if r.Kind == "expand" {
				node := v.Data.(wire.ExpandData).Node
				coverage["slot."+node.Slot.Kind]++
				coverage["node."+node.Completeness]++
			}
			if (r.Kind == "leaf" || r.Kind == "sample") && v.OK {
				pending = &rows[i]
			}
		case "unlisted", "malformed", "stale", "foreign":
			want := map[string]int{"unlisted": 2, "malformed": 5, "stale": 3, "foreign": 4}[r.Kind]
			if r.Exit != want || len(v.Reject.RuleRef) == 0 {
				return failure(r.Kind)
			}
			if r.Kind == "stale" && (q.Basis != last.Basis || q.Seat != last.Seat || q.CommandID == last.CommandID) {
				return failure("basis")
			}
			if r.Kind == "foreign" && (!foreignPrompt(q, seats, joins) || v.Reject.Code != "NOT_YOURS" || v.Rev != 0 || len(v.Now.Yours)+len(v.Now.WaitingOn)+len(v.Now.Where) > 0) {
				return failure("authority")
			}
		case "preview":
			d, ok := v.Data.(wire.PreviewData)
			if !ok || q.Cmd != "preview" || !tree.legal[pathKey(q, q.Action.Path)] {
				return failure("preview")
			}
			preview = d
			action = q.Action
			last = q
		case "write":
			if !v.OK || action == nil || q.Seat != last.Seat || q.Basis != last.Basis || !q.IsWrite() {
				return failure("write")
			}
			if q.Cmd == "undo" {
				if action.Kind != "undo" || !reflect.DeepEqual(q.To, action.Path[1].Number) {
					return failure("undo")
				}
			} else if !same(q.Action, action) {
				return failure("action")
			}
			d, ok := v.Data.(wire.WriteData)
			if !ok || !prefix(preview, d) {
				return failure("preview-prefix")
			}
			reason := ""
			if preview.Stop != nil {
				reason = preview.Stop.Reason
			}
			if r.Label != reason || r.Draws != 0 {
				return failure("draw-boundary")
			}
			if reason == "" {
				reason = "none"
			}
			coverage["stop."+reason]++
			coverage["kind."+action.Kind]++
			coverage["join."+joins[[2]string{q.Seat, q.Basis}]]++
			if q.Cmd == "undo" {
				coverage["control.undo"]++
			}
			clear(joins)
			if !tree.complete() {
				return failure("tree-incomplete")
			}
			tree = newTree()
			action = nil
			last = q
			reply = v
		case "retry":
			reply.Replayed = true
			if !same(q, last) || !same(v, reply) {
				return failure("retry")
			}
		case "script":
			if !v.OK {
				return failure("script")
			}
			tape = append(tape, q)
		default:
			return failure("unknown-row")
		}
		if v.OK && q.IsWrite() && !v.Replayed {
			seq++
			clear(terminal)
			if seq != r.Seq || !strings.HasPrefix(r.A, "sha256:") || !digest(strings.TrimPrefix(r.A, "sha256:")) || r.Draws != 0 {
				return failure("step")
			}
			states[seq] = r.A
		}
	}
	if pending != nil {
		return failure("settlement-missing")
	}
	if m.Reason != "terminal" {
		return failure("unfinished." + m.Reason)
	}
	if counts["new"] != 1 || m.Decisions <= 0 || seq != int64(m.Decisions+1) || counts["replay"] != int(seq) || counts["restore"] != int(seq) || counts["encode"] != counts["decode"] {
		return failure("coverage")
	}
	for _, s := range seats {
		if !terminal[s] {
			return failure("terminal")
		}
	}
	if p.Tapes[m.Setup] == "seeded" {
		for _, k := range []string{"write", "preview", "retry", "stale", "malformed"} {
			if counts[k] != m.Decisions {
				return failure("missing." + k)
			}
		}
		if len(seats) > 1 && counts["foreign"] != m.Decisions || counts["unlisted"] == 0 {
			return failure("negatives")
		}
	} else if hash(compact(tape)) != p.Tapes[m.Setup] {
		return failure("tape")
	}
	if !maps.Equal(coverage, m.Coverage) {
		return failure("coverage")
	}
	if p.Gate == "invariants" {
		if !tagged(p.Producer.Tags) {
			return "partial", "crash-requires-bge_test"
		}
		if !crashes["append"] || !crashes["synced"] || !crashes["checkpoint"] || len(crashes) != 3 {
			return failure("crash-coverage")
		}
	}
	if p.Tapes[m.Setup] != "seeded" {
		return "partial", "fixed-tape-only"
	}
	return "pass", ""
}

func prefix(preview wire.PreviewData, d wire.WriteData) bool {
	if len(preview.Events) > len(d.Events) {
		return false
	}
	for i, e := range preview.Events {
		if !same(e, d.Events[i].Event) {
			return false
		}
	}
	return true
}

// A denial on a made-up basis proves nothing about another seat's prompt.
func foreignPrompt(q wire.Request, seats []string, joins map[[2]string]string) bool {
	if (q.Cmd != "preview" && q.Cmd != "expand") || !slices.Contains(seats, q.Seat) {
		return false
	}
	if _, own := joins[[2]string{q.Seat, q.Basis}]; own {
		return false
	}
	for _, seat := range seats {
		if join, ok := joins[[2]string{seat, q.Basis}]; ok && join != "control" {
			return true
		}
	}
	return false
}
