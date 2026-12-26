// Package stream compares archived per-input streams without loading the producer.
package stream

import (
	"bge.invalid/engine/gate/trace/scope"

	"fmt"
	"io"
	"maps"
)

var (
	noBatch   = hash([]any{})
	noReceipt = hash(nil)
)

// The restricted schema (ASCII identifiers and digest values) needs only
// lexicographic keys and compact JSON to reconstruct the canonical H data.
func HeadHash(r Row) string {
	return hash(map[string]any{
		"seq": r.Seq, "stateHash": r.State, "rngCounter": r.Counter, "rngTraceDigest": r.Random,
		"decisionsDigest": r.Decisions, "viewHashes": r.Views, "eventDigests": r.Events,
	})
}

type frontier struct {
	last     Row // last fresh write, never a read or a retry
	receipts map[string]string
}

// Compare the original categories before verifying the derived head digest.
// Once rows match field for field, a single transition check covers both.
func (f *frontier) accept(p *Policy, s *Seed, i, j uint64, a, b Row) string {
	prev := f.last
	switch {
	case a.Index != i || b.Index != i:
		return "seed"
	case a.Step != j || b.Step != j || j >= p.Max:
		return "step"
	case a.Kind != b.Kind || (j == 0) != (a.Kind == "create"):
		return "kind"
	case !sameDigest(a.Input, b.Input) || a.Input == noReceipt || (p.Kind == "scripted" &&
		(j >= uint64(len(s.Inputs)) || a.Input != s.Inputs[j])):
		return "input"
	case a.Seq != b.Seq:
		return "seq"
	case !sameDigest(a.State, b.State) || a.State == noReceipt:
		return "state"
	case a.Counter != b.Counter || a.Counter < prev.Counter || !sameDigest(a.Random, b.Random) ||
		a.Random == noReceipt || (a.Random == noBatch) != (a.Counter == prev.Counter):
		return "random"
	case !sameDigest(a.Decisions, b.Decisions) || a.Decisions == noReceipt:
		return "decisions"
	case !sameSeats(s.Seats, a.Views, b.Views):
		return "views"
	case !sameSeats(s.Seats, a.Events, b.Events):
		return "events"
	case !sameDigest(a.Receipt, b.Receipt):
		return "receipts"
	}
	visible := 0
	for _, seat := range s.Seats {
		if a.Views[seat] == noReceipt {
			return "views"
		}
		if a.Events[seat] == noReceipt {
			return "events"
		}
		if a.Events[seat] != noBatch {
			visible++
		}
	}
	original, known := f.receipts[a.Input]
	switch a.Kind {
	case "create", "write":
		if a.Seq != prev.Seq+1 {
			return "seq"
		}
		if a.Receipt == noReceipt || known && original != noReceipt {
			return "receipts"
		}
		if visible == 0 || j == 0 && visible != len(s.Seats) {
			return "events"
		}
		if a.Head != b.Head || a.Head != HeadHash(a) {
			return "head"
		}
		f.last = a
		f.receipts[a.Input] = a.Receipt
	case "read", "preview", "reject", "retry":
		switch {
		case a.Seq != prev.Seq:
			return "seq"
		case a.State != prev.State:
			return "state"
		case a.Counter != prev.Counter || a.Random != noBatch:
			return "random"
		case a.Decisions != prev.Decisions:
			return "decisions"
		case !maps.Equal(a.Views, prev.Views):
			return "views"
		case visible != 0:
			return "events"
		case a.Head != prev.Head || b.Head != prev.Head:
			return "head"
		}
		if a.Kind == "retry" {
			if !known || a.Receipt != original {
				return "receipts"
			}
		} else {
			if a.Receipt != noReceipt {
				return "receipts"
			}
			if a.Kind == "reject" && !known {
				f.receipts[a.Input] = noReceipt
			}
		}
	default:
		return "kind"
	}
	return ""
}

func (f *frontier) join(p *Policy, s *Seed, i, n uint64, end End, t Terminal) string {
	last := f.last
	switch {
	case end.Index != i:
		return "seed"
	case n < 2 || end.Rows != n || (p.Kind == "scripted" && n != uint64(len(s.Inputs))):
		return "rows"
	case end.Steps == 0 || end.Steps != t.Steps || end.Steps+1 != last.Seq:
		return "steps"
	case end.Endpoint != p.Endpoint || end.Endpoint == "terminal" && last.Decisions != noBatch:
		return "endpoint"
	case t.Seq != last.Seq:
		return "seq"
	case t.State != last.State:
		return "state"
	case t.Counter != last.Counter:
		return "random"
	case !maps.Equal(t.Views, last.Views):
		return "views"
	case t.Receipt != last.Receipt:
		return "receipts"
	}
	return ""
}

func compareSeed(p *Policy, s *Seed, i uint64, w, l *Peer) (uint64, error) {
	x, ok := w.start(i, s.Seed)
	y, other := l.start(i, s.Seed)
	if !ok || !other {
		return 0, Failure{i, 0, "seed"}
	}
	f := frontier{receipts: map[string]string{}}
	for j := uint64(0); ; j++ {
		var a, b Row
		var u, v End
		if !w.next(&a, &u) || !l.next(&b, &v) {
			return 0, Failure{i, j, "format"}
		}
		if u.Type != v.Type {
			return 0, Failure{i, j, "rows"}
		}
		if u.Type == "end" {
			if field := f.join(p, s, i, j, u, x); field != "" {
				return 0, Failure{i, j, field}
			}
			if field := f.join(p, s, i, j, v, y); field != "" {
				return 0, Failure{i, j, field}
			}
			return j, nil
		}
		if field := f.accept(p, s, i, j, a, b); field != "" {
			return 0, Failure{i, j, field}
		}
	}
}

// Compare validates both streams against a plan and a separately supplied
// inventory. Inputs are plan, Windows manifest and stream, Linux manifest and stream.
func Compare(mode string, inputs [5]io.Reader, inv scope.Catalog) (string, error) {
	const limit = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(inputs[0], limit+1))
	var p Plan
	if err != nil || len(raw) > limit || !Decode(raw, &p) {
		return "", Failure{0, 0, "plan"}
	}
	if err := p.Validate(mode, inv); err != nil {
		return "", err
	}
	planSHA := sha(raw)
	w, l := Peer{OS: "windows"}, Peer{OS: "linux"}
	if field := w.Open(&p, planSHA, inputs[1], inputs[2]); field != "" {
		return "", Failure{0, 0, field}
	}
	if field := l.Open(&p, planSHA, inputs[3], inputs[4]); field != "" {
		return "", Failure{0, 0, field}
	}
	var total uint64
	for i := range p.Seeds {
		n, err := compareSeed(&p.Policy, &p.Seeds[i], uint64(i), &w, &l)
		if err != nil {
			return "", err
		}
		total += n
	}
	a, field := w.Finish(&p, total)
	if field != "" {
		return "", Failure{0, 0, field}
	}
	b, field := l.Finish(&p, total)
	if field != "" {
		return "", Failure{0, 0, field}
	}
	if a != b {
		return "", Failure{0, 0, "coverage"}
	}
	return fmt.Sprintf("%s comparison matched seeds=%d rows=%d", mode, len(p.Seeds), total), nil
}
