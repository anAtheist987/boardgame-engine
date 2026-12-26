package trace

import (
	"bge.invalid/engine/gate/trace/scope"

	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
)

// Kind is the caller's classification of the actual wire result.
type Kind string

const (
	Create  Kind = "create"
	Write   Kind = "write"
	Read    Kind = "read"
	Preview Kind = "preview"
	Reject  Kind = "reject"
	Retry   Kind = "retry"
)

type command struct{ seat, id string }

type frontier struct {
	match       string
	rows        int64
	head        Trace
	lastReceipt string
	successes   map[command]bool
	replies     map[string]string
	rev         map[string]int64
}

// Writer streams to a private sink. Calls are serialized with execution.
// It retains one terminal summary per seed and retry history for the active seed.
type Writer struct {
	offset int // global index of a standalone segment
	dst    io.Writer
	plan   plan
	os     string
	active *frontier
	ends   []terminal
	total  int64
	closed bool
	err    error
}

func failure(seed int, step int64, category string) error {
	return fmt.Errorf("seedIndex=%d step=%d category=%s", seed, step, category)
}

func (w *Writer) fail(category string) error {
	if w.err == nil {
		var step int64
		if w.active != nil {
			step = w.active.rows
		}
		w.err = failure(w.offset+len(w.ends), step, category)
	}
	return w.err
}

func (w *Writer) emit(line object) error {
	b, err := json.Marshal(line)
	if err != nil || len(b) >= 1<<20 {
		return w.fail("line")
	}
	b = append(b, '\n')
	n, err := w.dst.Write(b)
	if err != nil || n != len(b) {
		return w.fail("output")
	}
	return nil
}

// New validates the independent plan and producer metadata before emission.
func New(dst io.Writer, plan []byte, observed Metadata, inv scope.Catalog) (*Writer, error) {
	w := &Writer{dst: dst, os: observed.GOOS}
	if dst == nil || !w.plan.validate(plan, observed, inv) {
		return nil, w.fail("plan")
	}
	p := w.plan
	header := object{
		"type": "header", "format": "bge-c4-stream-v1", "manifestFormat": manifestFormat,
		"planSha256": observed.PlanSHA256, "runId": p.RunID, "game": p.Game, "wireGame": p.WireGame,
		"gitCommit": p.GitCommit, "goarch": p.GOARCH, "goos": w.os, "testBuild": true, "double": false,
		"sourceDigest": p.SourceDigest, "candidateDigest": p.CandidateDigest, "rulesDigest": p.RulesDigest,
		"configDigest": p.ConfigDigest, "canonVersion": p.CanonVersion, "rngVersion": p.RNGVersion,
		"policyDigest": p.Policy.Digest, "seats": p.Seats, "seedCount": len(p.Seeds),
	}
	if err := w.emit(header); err != nil {
		return nil, err
	}
	return w, nil
}

// Start checks the local seed and canonical creation config before execution.
func (w *Writer) Start(seedIndex int, seedHex string, config []byte) error {
	if w.err != nil || w.closed || w.active != nil || seedIndex != w.offset+len(w.ends) ||
		len(w.ends) >= len(w.plan.Seeds) || !hex64.MatchString(seedHex) {
		return w.fail("start")
	}
	s := w.plan.Seeds[len(w.ends)]
	cfg, ok := canonical(config)
	if !ok || !s.matches(cfg) || seedDigest(seedHex) != s.Digest {
		return w.fail("setup")
	}
	w.active = &frontier{successes: map[command]bool{}, replies: map[string]string{}, rev: map[string]int64{}}
	return w.emit(object{"type": "start", "seedIndex": seedIndex, "seedDigest": s.Digest})
}

type receipt struct {
	CommandID string  `json:"commandId"`
	Rev       int64   `json:"rev"`
	Events    []int64 `json:"events"`
	ViewHash  string  `json:"viewHash"`
}

func (f *frontier) fresh(kind Kind, s seed, req object, wireGame string, raw []byte, t Trace) string {
	cmd, _ := req["cmd"].(string)
	match, _ := req["match"].(string)
	seat, _ := req["seat"].(string)
	cid, _ := req["commandId"].(string)
	key := command{seat, cid}
	if !slices.Contains(s.Seats, seat) || !commandID.MatchString(cid) || f.successes[key] {
		return "identity"
	}
	if kind == Create {
		cfg, _ := req["config"].(object)
		if cmd != "new" || !id.MatchString(match) || req["game"] != wireGame || !s.matches(cfg) {
			return "creation"
		}
		f.match = match
	} else if match != f.match || (cmd != "commit" && cmd != "undo" && cmd != "draft") {
		return "write"
	}
	if problem := f.checkAdvance(kind, s, seat, t); problem != "" {
		return problem
	}
	for _, who := range s.Seats {
		if t.EventDigests[who] != emptyDigest {
			f.rev[who]++
		}
	}
	var r receipt
	if !closed(raw, &r) || r.CommandID != cid || r.Rev != f.rev[seat] || r.ViewHash != t.ViewHashes[seat] ||
		len(r.Events) != 2 || r.Events[0] < r.Rev || r.Events[1] < r.Events[0] || (kind == Create && r.Events[0] != 1) {
		return "receipt"
	}
	f.successes[key] = true
	return ""
}

// The writer seat is known only at capture. The stream always proves at
// least one visible batch, and a batch for each seat whose view changed.
func (f *frontier) checkAdvance(kind Kind, s seed, seat string, t Trace) string {
	if t.Seq != f.head.Seq+1 {
		return "seq"
	}
	if t.RNGCounter < f.head.RNGCounter || (t.RNGCounter == f.head.RNGCounter) != (t.RNGTraceDigest == emptyDigest) {
		return "rng"
	}
	visible := false
	for _, who := range s.Seats {
		if t.EventDigests[who] != emptyDigest {
			visible = true
			continue
		}
		if kind == Create || who == seat || t.ViewHashes[who] != f.head.ViewHashes[who] {
			return "events"
		}
	}
	if !visible {
		return "events"
	}
	return ""
}

func (f *frontier) silent(kind Kind, req object, input, result string, t Trace) string {
	if t.hash() != f.head.hash() {
		return "head"
	}
	cmd := req["cmd"].(string)
	switch kind {
	case Read:
		switch cmd {
		case "rule", "doctor":
		case "view", "expand", "log", "wait", "why":
			if req["match"] != f.match {
				return "match"
			}
		default:
			return "read"
		}
	case Preview:
		if cmd != "preview" || req["match"] != f.match {
			return "preview"
		}
	case Reject, Retry:
		// Only the receipt is checked for unsuccessful or replayed calls.
	case Create, Write:
		// Capture routes fresh writes to fresh, never here.
	}
	return f.checkSilentReceipt(kind, input, result)
}

func (f *frontier) checkSilentReceipt(kind Kind, input, result string) string {
	if kind != Retry && result != nullDigest {
		return "receipt"
	}
	switch kind {
	case Retry:
		if f.replies[input] != result {
			return "retry"
		}
	case Read, Preview:
	case Reject:
		// A denied replay must never replace an earlier successful receipt.
		if _, ok := f.replies[input]; !ok {
			f.replies[input] = result
		}
	case Create, Write:
		return "kind"
	default:
		return "kind"
	}
	return ""
}

// Capture observes exactly one main-path input. receiptBytes must be nil
// for an absent receipt. On retry supply the actual, possibly old receipt.
func (w *Writer) Capture(kind Kind, request, receiptBytes, stdout []byte) error {
	f := w.active
	if w.err != nil || f == nil || (kind == Create) != (f.rows == 0) {
		return w.fail("order")
	}
	i := len(w.ends)
	s := w.plan.Seeds[i]
	input := digest(request)
	if f.rows >= w.plan.Policy.MaxRows || w.total >= maxInt ||
		(len(s.Inputs) > 0 && (f.rows >= int64(len(s.Inputs)) || s.Inputs[f.rows] != input)) {
		return w.fail("input")
	}
	req, ok := canonical(request)
	cmd, _ := req["cmd"].(string)
	if !ok || req["v"] != json.Number("1") || !id.MatchString(cmd) || cmd == "test-ctl" {
		return w.fail("request")
	}
	result := nullDigest
	if receiptBytes != nil {
		if _, ok := canonical(receiptBytes); !ok {
			return w.fail("receipt")
		}
		result = digest(receiptBytes)
	}
	t, err := DecodeTrace(stdout, s.Seats)
	if err != nil {
		return w.fail("trace")
	}
	attempts, events := t.RNGTraceDigest, t.EventDigests
	if kind == Create || kind == Write {
		if problem := f.fresh(kind, s, req, w.plan.WireGame, receiptBytes, t); problem != "" {
			return w.fail(problem)
		}
		f.lastReceipt = result
		f.replies[input] = result
		f.head = t
	} else {
		if problem := f.silent(kind, req, input, result, t); problem != "" {
			return w.fail(problem)
		}
		attempts = emptyDigest
		events = make(map[string]string, len(s.Seats))
		for _, seat := range s.Seats {
			events[seat] = emptyDigest
		}
	}
	row := object{"type": "row", "seedIndex": w.offset + i, "step": f.rows, "kind": kind, "inputDigest": input,
		"seq": t.Seq, "stateHash": t.StateHash, "rngCounter": t.RNGCounter, "rngTraceDigest": attempts,
		"decisionsDigest": t.DecisionsDigest, "viewHashes": t.ViewHashes, "eventDigests": events,
		"receiptDigest": result, "headDigest": t.hash()}
	if err := w.emit(row); err != nil {
		return err
	}
	f.rows++
	w.total++
	return nil
}

// CheckViews compares the latest H head to an independent complete map of
// authorized View digests. This observation does not count as an input.
func (w *Writer) CheckViews(observed map[string]string) error {
	if w.err != nil || w.active == nil || w.active.rows == 0 {
		return w.fail("order")
	}
	if !maps.Equal(observed, w.active.head.ViewHashes) {
		w.err = failure(w.offset+len(w.ends), w.active.rows-1, "views")
	}
	return w.err
}

// End records the verified policy endpoint. A bound alone is insufficient.
func (w *Writer) End(endpoint string) error {
	f := w.active
	if w.err != nil || f == nil || f.head.Seq < 2 || endpoint != w.plan.Policy.Endpoint ||
		(endpoint == "terminal" && f.head.DecisionsDigest != emptyDigest) {
		return w.fail("endpoint")
	}
	i := len(w.ends)
	if n := len(w.plan.Seeds[i].Inputs); n > 0 && int64(n) != f.rows {
		return w.fail("input")
	}
	if err := w.emit(object{"type": "end", "seedIndex": w.offset + i, "rowCount": f.rows, "steps": f.head.Seq - 1, "endpoint": endpoint}); err != nil {
		return err
	}
	w.ends = append(w.ends, terminal{rows: f.rows, head: f.head, receipt: f.lastReceipt})
	w.active = nil
	return nil
}

// Segment starts one independent terminal walk at its global plan index.
// It emits no header or footer. The assembler must pass the resulting bytes
// through ResumeUnit against the entire independently frozen plan.
func Segment(dst io.Writer, index int, wireGame string, s Seed, maxRows int64) (*Writer, error) {
	if dst == nil || index < 0 || !id.MatchString(wireGame) || !hex64.MatchString(s.SeedHex) ||
		!digestID.MatchString(s.ConfigDigest) || !roster(s.Seats) || maxRows < 2 || maxRows > maxInt {
		return nil, failure(index, 0, "segment")
	}
	w := &Writer{dst: dst, offset: index}
	w.plan.WireGame = wireGame
	w.plan.Policy.MaxRows = maxRows
	w.plan.Policy.Endpoint = "terminal"
	w.plan.Seeds = []seed{{setup: setup{s.ConfigDigest, s.Seats}, Digest: seedDigest(s.SeedHex)}}
	return w, nil
}
