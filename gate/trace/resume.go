package trace

import (
	"bytes"
	"encoding/json"
	"maps"
)

// Match the exact key order emitted by json.Marshal on the writer's maps.
// Re-encoding below rejects duplicate, unknown, omitted and mis-cased keys,
// alternate escaping, whitespace and noncanonical numbers.
type unitRow struct {
	Decisions string            `json:"decisionsDigest"`
	Events    map[string]string `json:"eventDigests"`
	Head      string            `json:"headDigest"`
	Input     string            `json:"inputDigest"`
	Kind      Kind              `json:"kind"`
	Receipt   string            `json:"receiptDigest"`
	Counter   int64             `json:"rngCounter"`
	Attempts  string            `json:"rngTraceDigest"`
	Index     int               `json:"seedIndex"`
	Seq       int64             `json:"seq"`
	State     string            `json:"stateHash"`
	Step      int64             `json:"step"`
	Type      string            `json:"type"`
	Views     map[string]string `json:"viewHashes"`
}

func exactLine(line []byte, record any) bool {
	b, err := json.Marshal(record)
	return err == nil && bytes.Equal(line, b)
}

// ResumeUnit verifies one complete next seed from an authenticated local
// checkpoint. JT binds its exact bytes to the original plan, run and OS.
// No bytes reach the destination until the entire segment passes.
func (w *Writer) ResumeUnit(unit []byte) error {
	i := len(w.ends)
	if w.err != nil || w.closed || w.active != nil || i >= len(w.plan.Seeds) {
		return w.fail("order")
	}
	s := w.plan.Seeds[i]
	start, rest, ok := bytes.Cut(unit, []byte{'\n'})
	if !ok || len(start) >= 1<<20 || !exactLine(start, object{"type": "start", "seedIndex": i, "seedDigest": s.Digest}) {
		return w.fail("start")
	}
	f := frontier{replies: make(map[string]string)}
	fail := func(category string) error {
		w.err = failure(i, f.rows, category)
		return w.err
	}
	for {
		line, tail, ok := bytes.Cut(rest, []byte{'\n'})
		if !ok || len(line) == 0 || len(line) >= 1<<20 {
			return fail("line")
		}
		if len(tail) == 0 {
			if f.head.Seq < 2 || (w.plan.Policy.Endpoint == "terminal" && f.head.DecisionsDigest != emptyDigest) ||
				!exactLine(line, object{"type": "end", "seedIndex": i, "rowCount": f.rows, "steps": f.head.Seq - 1, "endpoint": w.plan.Policy.Endpoint}) {
				return fail("endpoint")
			}
			if len(s.Inputs) > 0 && f.rows != int64(len(s.Inputs)) {
				return fail("input")
			}
			break
		}
		if f.rows >= w.plan.Policy.MaxRows || f.rows >= maxInt-w.total {
			return fail("bound")
		}
		var r unitRow
		if json.Unmarshal(line, &r) != nil || !exactLine(line, &r) {
			return fail("row")
		}
		if r.Type != "row" || r.Index != i || r.Step != f.rows || (r.Kind == Create) != (f.rows == 0) {
			return fail("order")
		}
		if len(s.Inputs) > 0 && (f.rows >= int64(len(s.Inputs)) || s.Inputs[f.rows] != r.Input) {
			return fail("input")
		}
		if problem := f.restoreRow(s, r); problem != "" {
			return fail(problem)
		}
		f.rows++
		rest = tail
	}
	n, err := w.dst.Write(unit)
	if err != nil || n != len(unit) {
		return fail("output")
	}
	w.ends = append(w.ends, terminal{rows: f.rows, head: f.head, receipt: f.lastReceipt})
	w.total += f.rows
	return nil
}

func (f *frontier) restoreRow(s seed, r unitRow) string {
	if r.Seq < 1 || r.Seq > maxInt || r.Counter < 0 || r.Counter > maxInt ||
		!digests(r.Input, r.State, r.Decisions, r.Attempts, r.Receipt, r.Head) ||
		!seatMap(r.Views, s.Seats) || !seatMap(r.Events, s.Seats) ||
		r.Input == nullDigest || r.Input == emptyDigest || r.Receipt == emptyDigest {
		return "evidence"
	}
	if r.Kind == Create || r.Kind == Write {
		if prior, ok := f.replies[r.Input]; r.Receipt == nullDigest || (ok && prior != nullDigest) {
			return "receipt"
		}
		t := Trace{Seq: r.Seq, RNGCounter: r.Counter, StateHash: r.State, DecisionsDigest: r.Decisions,
			RNGTraceDigest: r.Attempts, ViewHashes: r.Views, EventDigests: r.Events}
		if problem := f.checkAdvance(r.Kind, s, "", t); problem != "" {
			return problem
		}
		if r.Head != t.hash() {
			return "head"
		}
		f.head = t
		f.replies[r.Input] = r.Receipt
		f.lastReceipt = r.Receipt
		return ""
	}
	// Silent rows carry empty deltas. Compare all retained fields and the
	// original head hash, including the preceding write's actual batches.
	h := f.head
	if r.Seq != h.Seq || r.Counter != h.RNGCounter || r.State != h.StateHash || r.Decisions != h.DecisionsDigest ||
		!maps.Equal(r.Views, h.ViewHashes) || r.Head != h.hash() {
		return "head"
	}
	if r.Attempts != emptyDigest {
		return "rng"
	}
	for _, event := range r.Events {
		if event != emptyDigest {
			return "events"
		}
	}
	return f.checkSilentReceipt(r.Kind, r.Input, r.Receipt)
}
