package judge

import (
	"encoding/json"
	"slices"
	"strings"

	"bge.invalid/engine/wire"
)

type anchor struct {
	seat string
	seq  int64
}

type exchange struct {
	anchor
	request, reply string
}

type tape map[exchange]int

func (t tape) take(r *row) bool {
	x := exchange{anchor{r.Seat, r.Seq}, r.Request, r.Reply}
	if t[x] == 0 {
		return false
	}
	t[x]--
	if t[x] == 0 {
		delete(t, x)
	}
	return true
}

// Keep references to the original packets. Decode the standalone reads
// in seat history order, independently of the order of worlds in the file.
type observation struct {
	view, write string
	world       string
	unchanged   bool
	hasWait     bool
	hasLog      bool
	reads       []*row
}

func private(p plan, rows []row) string {
	observations := map[anchor]*observation{}
	changes := map[anchor]map[string]bool{}
	sampled := map[anchor]map[string]bool{}
	owners := map[string]string{}
	for _, k := range p.Partitions {
		owners[k.Label] = k.Owner
	}
	expected := tape{}
	states := map[int64]string{}
	nextDraws := map[anchor]*row{}
	found := map[string]bool{}
	var last int64
	var match string
	var seats []string
	for i := range rows {
		r := &rows[i]
		// Only commands contribute exchanges. A checkpoint or sampler
		// record cannot supply tape credit for a surplus pair.
		switch r.Kind {
		case "encode", "decode", "replay", "restore", "world", "change", "witness", "draws", "unchanged":
			if r.Request != "" || r.Reply != "" {
				return "probe-tape"
			}
			continue
		}
		if r.Kind == "new" {
			q, err := wire.DecodeRequest([]byte(r.Request))
			if err != nil || q.Cmd != "new" || match != "" {
				return "setup"
			}
			match, seats = q.Match, q.Config.Seats
		}
		if r.Reply == "" {
			continue
		}
		var who struct{ Cmd, Seat, Match string }
		// Deliberately malformed actions still have a bound match and seat.
		if json.Unmarshal([]byte(r.Request), &who) != nil || who.Match != match || !slices.Contains(seats, who.Seat) {
			return "binding"
		}
		for _, k := range p.Partitions {
			if strings.Contains(r.Reply, k.Token) || r.Kind == "pair" && strings.Contains(r.B, k.Token) {
				if who.Seat != k.Owner {
					return "canary"
				}
				found[k.Label] = true
			}
		}
		key := anchor{who.Seat, last}
		switch r.Kind {
		case "pair", "retry", "settle":
			continue
		case "view":
			if !exactPacket(wire.Request{V: 1, Match: match, Seat: key.seat, Cmd: "view"}, r.Request) {
				return "binding"
			}
			o := observations[key]
			if o == nil {
				o = &observation{}
				observations[key] = o
			}
			if o.view != "" && o.view != r.Reply {
				return "view"
			}
			o.view = r.Reply
		}
		if r.Kind != "view" && (who.Cmd == "wait" || who.Cmd == "log" || who.Cmd == "view") {
			// Scripted reads have their own exact pairs. They still need
			// successful replies of the requested variant.
			v, err := wire.DecodeResponse([]byte(r.Reply))
			if err != nil || !v.OK || !readType(who.Cmd, v.Data) {
				return "pair"
			}
		}
		// A write is probed in the preceding world, but its receipt and
		// visible batch belong to the new frontier. Stops exclude only the
		// write comparison, never its draw proof.
		if r.Kind == "new" || r.Kind == "write" || r.Kind == "script" && r.Seq > 0 {
			if r.Seq != last+1 {
				return "step"
			}
			last = r.Seq
			states[last] = r.A
			observations[anchor{who.Seat, last}] = &observation{write: r.Reply}
			if r.Kind == "new" {
				continue
			}
			nextDraws[key] = r
			if r.Label != "" {
				continue
			}
		}
		expected[exchange{key, r.Request, r.Reply}]++
	}

	for i := range rows {
		r := &rows[i]
		key := anchor{r.Seat, r.Seq}
		o := observations[key]
		switch r.Kind {
		case "world":
			if o == nil || o.view == "" || o.world != "" || r.A != states[r.Seq] || !strings.HasPrefix(r.B, "sha256:") || !digest(strings.TrimPrefix(r.B, "sha256:")) {
				return "world"
			}
			if p.review {
				if r.Label == "changed" && r.A != r.B {
					sampled[key] = map[string]bool{}
				} else if r.Label != "unchanged" || r.A != r.B {
					return "world"
				}
			} else if r.A == r.B {
				return "world"
			}
			o.world = r.B
			changes[key] = map[string]bool{}
		case "change":
			owner, known := owners[r.Label]
			if sampled[key] == nil || sampled[key][r.Label] || known && owner == r.Seat || !known && !slices.Contains(p.disclosures, r.Label) {
				return "sampler-label"
			}
			sampled[key][r.Label] = true
		case "witness":
			if p.review && !sampled[key][r.Label] {
				return "witness"
			}
			if changes[key] == nil || r.A == r.B || !digest(r.A) || !digest(r.B) {
				return "witness"
			}
			changes[key][r.Label] = true
		case "pair":
			if o == nil || o.world == "" || r.Reply == "" || r.Reply != r.B {
				return "differential"
			}
			var q struct{ Cmd, Seat string }
			if json.Unmarshal([]byte(r.Request), &q) != nil || q.Seat != r.Seat {
				return "binding"
			}
			if q.Cmd == "wait" || q.Cmd == "log" {
				o.hasWait = o.hasWait || q.Cmd == "wait"
				o.hasLog = o.hasLog || q.Cmd == "log"
				o.reads = append(o.reads, r)
			} else if !expected.take(r) {
				return "probe-tape"
			}
		case "unchanged":
			if o == nil || o.world == "" || o.unchanged || r.A != o.world || r.A != r.B {
				return "unchanged"
			}
			o.unchanged = true
		case "draws":
			if o == nil || o.world == "" || !drawPair(nextDraws[key], r) {
				return "draws"
			}
			delete(nextDraws, key)
		}
	}
	if p.review && len(found) == 0 {
		return "canary-missing"
	}
	for _, k := range p.Partitions {
		if !p.review && !found[k.Label] {
			return "canary-missing"
		}
		if !slices.Contains(seats, k.Owner) {
			return "witness-missing"
		}
	}
	// An owner with no other observer cannot produce a positive witness.
	if len(seats) < 2 && (!p.review || len(p.disclosures) == 0) {
		return "witness-missing"
	}
	for _, s := range seats {
		var history seatHistory
		for i := int64(1); i <= last; i++ {
			key := anchor{s, i}
			o := observations[key]
			if o == nil || !o.unchanged {
				return "probe-coverage"
			}
			if reason := history.check(match, s, o, expected); reason != "" {
				return reason
			}
			if p.review {
				if labels, ok := sampled[key]; ok && len(labels) == 0 {
					return "sampler-label"
				}
				continue
			}
			for _, part := range p.Partitions {
				if part.Owner != s && !changes[key][part.Label] {
					return "witness-missing"
				}
			}
		}
	}
	if len(expected) > 0 || len(nextDraws) > 0 {
		return "probe-coverage"
	}
	return ""
}

func readType(cmd string, data wire.Data) bool {
	switch data.(type) {
	case wire.ViewData:
		return cmd == "view"
	case wire.WaitData:
		return cmd == "wait"
	case wire.LogData:
		return cmd == "log"
	}
	return false
}
