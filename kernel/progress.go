package kernel

import (
	"errors"
	"maps"
	"slices"
	"sort"

	"bge.invalid/engine/kernel/wire"
)

// Row is one nonempty seat batch. Offset is an opaque journal position,
// Events the cumulative visible count. No global position goes on the wire.
type Row struct {
	Offset int64
	Seq    int64
	Events int64
}

// Progress is a disposable index over the authorized seat's durable rows.
// It contains no events or independently persisted counters.
type Progress []Row

func (p Progress) Rev() wire.Nat { return int64(len(p)) }

func (p Progress) Count() int64 {
	if len(p) == 0 {
		return 0
	}
	return p[len(p)-1].Events
}

// Target translates a visible rank to the journal row for undo.
func (p Progress) Target(rev wire.Nat, floor int64) (Row, bool) {
	if rev < 1 || rev >= p.Rev() || p[rev-1].Seq < floor {
		return Row{}, false
	}
	return p[rev-1], true
}

// Ready is a snapshot predicate. H owns deadlines and reauthorization.
func (p Progress) Ready(after *wire.Nat, actionable, terminal bool) (bool, string) {
	if after != nil && (*after < 0 || *after > p.Rev()) {
		return false, "USAGE"
	}
	return terminal || actionable && (after == nil || *after < p.Rev()), ""
}

func CloneEvent(e wire.VisibleEvent) wire.VisibleEvent {
	e.Fields = maps.Clone(e.Fields)
	e.RuleRef = slices.Clone(e.RuleRef)
	return e
}

// Page reads only frozen seat projections. Later reveals never cause an old
// event to be projected again. A failed read returns no partial results.
func (p Progress) Page(after, limit int64, read func(offset int64) ([]wire.VisibleEvent, error)) (wire.LogData, string) {
	if after < 0 || after > p.Count() || limit < 1 || limit > 200 {
		return wire.LogData{}, "USAGE"
	}
	out := wire.LogData{After: after, Events: []wire.StreamEvent{}}
	start := sort.Search(len(p), func(i int) bool { return p[i].Events > after })
	for i := start; i < len(p) && int64(len(out.Events)) < limit; i++ {
		prev := p[:i].Count()
		events, err := read(p[i].Offset)
		if err != nil || p[i].Events-prev != int64(len(events)) {
			return wire.LogData{}, "STORE_FAULT"
		}
		for _, e := range events[out.After-prev:] {
			out.After++
			out.Events = append(out.Events, wire.StreamEvent{EventID: out.After, Rev: int64(i + 1), Event: CloneEvent(e)})
			if int64(len(out.Events)) == limit {
				break
			}
		}
	}
	return out, ""
}

// Number assigns a proposed row its contiguous event IDs and revision.
func (p Progress) Number(batch []wire.VisibleEvent) ([]wire.StreamEvent, error) {
	if len(batch) == 0 || p.Rev() >= wire.MaxInt || int64(len(batch)) > wire.MaxInt-p.Count() {
		return nil, errors.New("invalid visible batch")
	}
	events := make([]wire.StreamEvent, len(batch))
	for i, e := range batch {
		events[i] = wire.StreamEvent{EventID: p.Count() + int64(i) + 1, Rev: p.Rev() + 1, Event: CloneEvent(e)}
	}
	return events, nil
}
