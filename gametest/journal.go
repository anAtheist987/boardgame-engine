package gametest

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"bge.invalid/engine/gametest/internal/evidence"
	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/wire"
)

type identity struct{ seat, id string }
type record struct {
	request wire.Request
	reply   []byte
	step    *exec.Step
}
type progress struct{ rev, events int64 }
type logbook struct {
	records []record
	steps   []*exec.Step
	byID    map[identity]int
	rows    map[string]progress
}

func newLog() logbook {
	return logbook{byID: map[identity]int{}, rows: map[string]progress{}}
}

func (l *logbook) lookup(q wire.Request) (wire.Response, bool) {
	i, ok := l.byID[identity{q.Seat, q.CommandID}]
	if !ok {
		return wire.Response{}, false
	}
	rec := l.records[i]
	a, _ := wire.Digest(q)
	b, _ := wire.Digest(rec.request)
	if a != b {
		return wire.Failure("ID_REUSE"), true
	}
	r, err := wire.DecodeResponse(rec.reply)
	if err != nil {
		return wire.Failure("STORE_FAULT"), true
	}
	r.Replayed = true
	return r, true
}

func events(batch []wire.VisibleEvent) []wire.VisibleEvent {
	out := slices.Clone(batch)
	for i, e := range batch {
		out[i] = kernel.CloneEvent(e)
	}
	return out
}

func freeze(s *exec.Step) *exec.Step {
	if s == nil {
		return nil
	}
	copy := *s
	copy.Random = slices.Clone(s.Random)
	copy.Facts = slices.Clone(s.Facts)
	copy.Issued = slices.Clone(s.Issued)
	copy.Projections = slices.Clone(s.Projections)
	copy.Batches = maps.Clone(s.Batches)
	for seat, batch := range s.Batches {
		copy.Batches[seat] = events(batch)
	}
	return &copy
}

// Mirror the in-memory invariants of internal/storage.validateHistory.
// File checksums, sync and torn tails are exercised by the host tests.
func (l *logbook) valid(q wire.Request, r wire.Response, s *exec.Step) bool {
	b, err := wire.Canonical(r)
	if err != nil {
		return false
	}
	if _, err = wire.DecodeResponse(b); err != nil {
		return false
	}
	if !r.OK {
		switch r.Reject.Code {
		case "ID_REUSE", "EXISTS", "LEASE_HELD", "ORDER_BLOCKED", "CONFIRM_REQUIRED", "UNSUPPORTED", "BAD_CURSOR", "UNKNOWN_REF":
			return false
		}
		return r.ExitCode() == wire.ExitRejected && s == nil
	}
	if s == nil || s.Seq != int64(len(l.steps)+1) || s.UndoFloor < 1 {
		return false
	}
	hash, ok := strings.CutPrefix(s.StateHash, "sha256:")
	if !ok || len(hash) != 64 || strings.Trim(hash, "0123456789abcdef") != "" {
		return false
	}
	if s.UndoFloor != s.Seq && (s.Seq == 1 || q.Cmd == "undo" || s.UndoFloor != l.steps[len(l.steps)-1].UndoFloor) {
		return false
	}
	if _, err := wire.Canonical(s); err != nil {
		return false
	}
	var facts []exec.Fact
	if json.Unmarshal(s.Facts, &facts) != nil || len(facts) == 0 {
		return false
	}
	if canonical, err := wire.Canonical(facts); err != nil || !bytes.Equal(canonical, s.Facts) {
		return false
	}
	for _, f := range facts {
		if !wire.ValidID(f.Kind) || f.Ver <= 0 || !kernel.ValidRefs(f.RuleRef) || f.Audience == nil || !slices.IsSorted(f.Audience) || !kernel.UniqueIDs(f.Audience) || len(f.Body) == 0 || f.Body[0] != '{' {
			return false
		}
	}
	for _, raw := range []json.RawMessage{s.Random, s.Issued, s.Projections} {
		if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
			return false
		}
	}
	if q.Cmd == "new" {
		for _, seat := range q.Config.Seats {
			if len(s.Batches[seat]) == 0 {
				return false
			}
		}
	}
	for seat, batch := range s.Batches {
		if !wire.ValidID(seat) || len(batch) == 0 || l.rows[seat].events+int64(len(batch)) > wire.MaxInt {
			return false
		}
		for _, ev := range batch {
			if !wire.ValidID(ev.Kind) || ev.Source != "engine" && ev.Source != "referee" || !kernel.ValidRefs(ev.RuleRef) || !wire.ValidFields(ev.Fields) {
				return false
			}
		}
	}
	row, batch := l.rows[q.Seat], s.Batches[q.Seat]
	if len(batch) == 0 || r.Receipt.Rev != row.rev+1 || r.Receipt.Events != [2]int64{row.events + 1, row.events + int64(len(batch))} {
		return false
	}
	if q.Cmd != "new" {
		data, ok := r.Data.(wire.WriteData)
		if !ok || len(data.Events) != len(batch) {
			return false
		}
		for i, e := range data.Events {
			a, b := e.Event, batch[i]
			if a.Kind != b.Kind || a.Source != b.Source || !slices.Equal(a.RuleRef, b.RuleRef) || !maps.Equal(a.Fields, b.Fields) {
				return false
			}
		}
	}
	return true
}

func (l *logbook) append(q wire.Request, r wire.Response, s *exec.Step) {
	reply, _ := wire.Canonical(r)
	l.add(record{q, reply, freeze(s)})
}

func (l *logbook) add(rec record) {
	q := rec.request
	l.byID[identity{q.Seat, q.CommandID}] = len(l.records)
	l.records = append(l.records, rec)
	if rec.step == nil {
		return
	}
	l.steps = append(l.steps, rec.step)
	for seat, batch := range rec.step.Batches {
		row := l.rows[seat]
		l.rows[seat] = progress{row.rev + 1, row.events + int64(len(batch))}
	}
}

// Journal is a snapshot of successful writes. Index zero is creation.
// Records also counts durable denials. Neither includes idempotent retries.
type Journal struct {
	source
	steps   []*exec.Step
	records int
}
type source = evidence.Source

// Journal captures the current prefix without copying immutable records.
func (m *Match) Journal() Journal {
	steps := slices.Clip(m.log.steps)
	return Journal{steps: steps, records: len(m.log.records), source: func(i int) ([]byte, []byte) {
		return slices.Clone(steps[i].Facts), slices.Clone(steps[i].Issued)
	}}
}

func (j Journal) Len() int               { return len(j.steps) }
func (j Journal) Records() int           { return j.records }
func (j Journal) StateHash(i int) string { return j.steps[i].StateHash }
func (j Journal) UndoFloor(i int) int64  { return j.steps[i].UndoFloor }
func (j Journal) Events(i int, seat string) []wire.VisibleEvent {
	return events(j.steps[i].Batches[seat])
}

// Equal compares all private and visible evidence of two successful writes.
func (j Journal) Equal(i int, other Journal, k int) bool {
	a, err := wire.Canonical(j.steps[i])
	b, err2 := wire.Canonical(other.steps[k])
	return err == nil && err2 == nil && bytes.Equal(a, b)
}

// Draw is an accepted game draw with its rule citations.
type Draw struct {
	Bound   wire.Pos
	Result  wire.Nat
	RuleRef wire.Refs
}

func (j Journal) Draws(i int) []Draw {
	var attempts []kernel.Attempt
	if json.Unmarshal(j.steps[i].Random, &attempts) != nil {
		panic("invalid draw trace")
	}
	var draws []Draw
	for _, a := range attempts {
		if a.Accepted {
			draws = append(draws, Draw{a.Bound, *a.Result, a.RuleRef})
		}
	}
	return draws
}

// SameDraws checks even rejected attempts and counter positions.
func (j Journal) SameDraws(i int, other Journal, k int) bool {
	return bytes.Equal(j.steps[i].Random, other.steps[k].Random)
}
