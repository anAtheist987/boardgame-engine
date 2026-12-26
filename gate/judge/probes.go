package judge

import (
	"bytes"
	"crypto/sha256"
	stdhash "hash"
	"slices"

	"bge.invalid/engine/wire"
)

func exactPacket(v any, raw string) bool {
	b, err := wire.Canonical(v)
	return err == nil && string(b) == raw
}

func guidanceFits(v wire.Response) bool {
	return len(canon(struct {
		Now   wire.Now   `json:"now"`
		Next  []string   `json:"next"`
		Links wire.Links `json:"links"`
	}{v.Now, v.Next, v.Links})) <= 150
}

// Wait and log point back to view. Only view itself offers expand/wait
// and a view link. All three keep the same Now, even when the executor
// drops navigation to stay under the 150-byte guidance budget.
func probeReply(match, seat string, view wire.Response) wire.Response {
	v := wire.Response{V: 1, OK: true, Rev: view.Rev, Now: view.Now}
	if !slices.Equal(v.Now.Where, []string{"terminal"}) {
		v.Next = []string{"bge view -m " + match + " -s " + seat}
		if !guidanceFits(v) {
			v.Next = nil
		}
	}
	return v
}

type seatHistory struct {
	rev, count int64
	view       string
	sum        []byte
}

const pageSize = 200

func (h *seatHistory) check(match, seat string, o *observation, expected tape) string {
	view, err := wire.DecodeResponse([]byte(o.view))
	d, ok := view.Data.(wire.ViewData)
	if err != nil || !ok || view.Rev < 1 || view.Rev < h.rev || view.Rev > h.rev+1 || view.Rev == h.rev && h.view != o.view {
		return "probe-view"
	}
	// Multiple log pages can leave two or more reads even without a wait.
	if !o.hasWait || !o.hasLog {
		return "probe-coverage"
	}
	reply := probeReply(match, seat, view)
	terminal := slices.Equal(view.Now.Where, []string{"terminal"})
	reply.Data = wire.WaitData{View: d.View, TimedOut: len(d.View.Prompts) == 0 && !terminal}
	wait := wire.Request{V: 1, Match: match, Seat: seat, Cmd: "wait", Timeout: 1}
	if !exactPacket(wait, o.reads[0].Request) {
		return "probe-wait"
	}
	// The two replies are byte-identical. Check one against the complete
	// reconstructed response, including its concrete data variant.
	v, err := wire.DecodeResponse([]byte(o.reads[0].Reply))
	if _, ok := v.Data.(wire.WaitData); err != nil || !ok || !exactPacket(reply, o.reads[0].Reply) {
		return "probe-wait"
	}

	batch, ok := h.batch(o.write, view.Rev, d)
	if !ok {
		return "probe-receipt"
	}
	return h.checkLog(match, seat, o, expected, reply, batch)
}

// Creation records the range only. All later writes also carry the exact
// actor-visible events, even when a stop excluded the write from pairing.
type visibleBatch struct {
	end    int64
	events []wire.StreamEvent
}

func (h seatHistory) batch(raw string, rev int64, view wire.ViewData) (visibleBatch, bool) {
	if raw == "" {
		return visibleBatch{}, true
	}
	w, err := wire.DecodeResponse([]byte(raw))
	if err != nil || w.Receipt == nil || w.Rev != rev || rev != h.rev+1 || w.Receipt.Events[0] != h.count+1 {
		return visibleBatch{}, false
	}
	end := w.Receipt.Events[1]
	switch x := w.Data.(type) {
	case wire.ViewData:
		return visibleBatch{end: end}, h.rev == 0 && same(x, view)
	case wire.WriteData:
		return visibleBatch{end, x.Events}, h.rev != 0 && same(x.View, view.View)
	}
	return visibleBatch{}, false
}

func (h seatHistory) event(sum stdhash.Hash, batch visibleBatch, id int64, e wire.StreamEvent) bool {
	if e.EventID != id {
		return false
	}
	// Canonical JSON has no literal LF within an event. Compare the old
	// prefix at its last ID, even in the middle of a page.
	b, err := wire.Canonical(e)
	if err != nil {
		return false
	}
	sum.Write(b)
	sum.Write([]byte{'\n'})
	if id <= h.count {
		return id != h.count || bytes.Equal(sum.Sum(nil), h.sum)
	}
	if e.Rev != h.rev+1 {
		return false
	}
	if id == 1 {
		return same(e.Event, wire.VisibleEvent{Kind: "created", Source: "engine", RuleRef: wire.Refs{"BGE:wire#control"}})
	}
	if batch.events == nil {
		return true
	}
	j := id - h.count - 1
	return j < int64(len(batch.events)) && exactPacket(batch.events[j], string(b))
}

func (h *seatHistory) checkLog(match, seat string, o *observation, expected tape, reply wire.Response, batch visibleBatch) string {
	// Capture emits the extra series before the ordinary tape. Reserve it
	// first so an identical scripted page cannot consume the only copy.
	after := int64(0)
	log := wire.Request{V: 1, Match: match, Seat: seat, Cmd: "log", After: &after, Limit: pageSize}
	sum := sha256.New()
	for i, r := range o.reads[1:] {
		if !exactPacket(log, r.Request) {
			return "probe-cursor"
		}
		v, err := wire.DecodeResponse([]byte(r.Reply))
		page, ok := v.Data.(wire.LogData)
		reply.Data = page
		if err != nil || !ok || !exactPacket(reply, r.Reply) {
			return "probe-log"
		}
		for _, e := range page.Events {
			after++
			if !h.event(sum, batch, after, e) {
				return "probe-event"
			}
		}
		if page.After != after {
			return "probe-cursor"
		}
		if len(page.Events) == pageSize {
			continue
		}
		if after < h.count || (after > h.count) != (reply.Rev > h.rev) || batch.end != 0 && batch.end != after {
			return "probe-history"
		}
		if !matchReads(o.reads, i+2, expected) {
			return "probe-tape"
		}
		*h = seatHistory{reply.Rev, after, o.view, sum.Sum(nil)}
		return ""
	}
	return "probe-coverage"
}

// The required wait and log pages have distinct requests. When scripted
// reads follow, compare all answers at this seat and sequence by the full
// request bytes. Only scripted pairs spend ordinary tape entries.
func matchReads(reads []*row, required int, expected tape) bool {
	if len(reads) == required {
		return true
	}
	answers := make(map[string]string)
	for i, r := range reads {
		if reply, ok := answers[r.Request]; ok && reply != r.Reply {
			return false
		}
		answers[r.Request] = r.Reply
		if i >= required && !expected.take(r) {
			return false
		}
	}
	return true
}
