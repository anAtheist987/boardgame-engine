//go:build bge_test

package host

import (
	"errors"
	"maps"
	"os"
	"slices"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

var errUnsupportedSample = errors.New("UNSUPPORTED")

// TestResample runs only on an operator-selected disposable clone. A failing
// sampler sees a detached replay and cannot modify the confirmed engine.
func (s *Server) TestResample(id, observer string, seed [32]byte) (out ResampleData, err error) {
	if !wire.ValidID(id) || !wire.ValidID(observer) || !s.enter() {
		return ResampleData{}, ErrStore
	}
	defer s.active.Done()
	m := s.slot(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	defer func() {
		if recover() != nil {
			out, err = ResampleData{}, ErrStore
		}
	}()
	if m.suspended || m.hooks.anchor != nil || len(m.grants) != 0 || m.hooks.force {
		return ResampleData{}, ErrStore
	}
	info, statErr := os.Lstat(m.dir)
	if statErr != nil || !info.IsDir() {
		return ResampleData{}, ErrStore
	}
	if a, err := m.loadAnchor(); err != nil || a != nil {
		return ResampleData{}, ErrStore
	}
	m.hooks.sampling = true
	defer func() { m.hooks.sampling = false }()
	if m.recover() != "" || m.engine == nil || !slices.Contains(m.seats, observer) {
		return ResampleData{}, ErrStore
	}
	if t := m.hooks.twin; t != nil && !t.sampleAt(observer, seed, m.hooks.through) {
		return ResampleData{}, ErrStore
	}

	scratch, a, err := m.detached()
	if err != nil {
		return ResampleData{}, ErrStore
	}
	a.Observer, a.Seed = observer, seed
	out, a.Effective, a.Witness, err = m.applySample(&scratch, &a)
	if err != nil || !out.WitnessedChange {
		return out, err
	}
	if a.Effective == a.Original || m.installAnchor(a) != nil {
		return ResampleData{}, ErrStore
	}
	if m.hooks.twin != nil && !m.sampleSeal(&a, true) {
		m.suspend()
		return ResampleData{}, ErrStore
	}
	m.frontier = scratch
	m.hooks.anchor = &a
	m.hooks.trace = traceCache{}
	return out, nil
}

// Every committed transaction has a writer row. Merge the visible indexes
// only inside this trusted control, without assuming the observer saw all rows.
func (m *match) detached() (frontier, cloneAnchor, error) {
	offsets := make(map[int64]int64)
	for _, seat := range m.seats {
		rows, err := m.log.Rows(seat)
		if err != nil {
			return frontier{}, cloneAnchor{}, ErrStore
		}
		for _, r := range rows {
			if old, ok := offsets[r.Seq]; ok && old != r.Offset {
				return frontier{}, cloneAnchor{}, ErrStore
			}
			offsets[r.Seq] = r.Offset
		}
	}
	var scratch frontier
	var through prefix
	recovery := m.recovery(&scratch)
	a := cloneAnchor{Match: m.id}
	for seq := int64(1); seq <= int64(len(offsets)); seq++ {
		offset, ok := offsets[seq]
		if !ok {
			return frontier{}, cloneAnchor{}, ErrStore
		}
		rec, err := m.log.Read(offset)
		if err != nil || through.advance(rec) != nil || recovery.Replay(rec) != nil {
			return frontier{}, cloneAnchor{}, ErrStore
		}
		a.Original = rec.Step.StateHash
	}
	if through.Seq == 0 || scratch.engine == nil || !slices.Equal(scratch.seats, m.seats) {
		return frontier{}, cloneAnchor{}, ErrStore
	}
	a.Seq, a.Prefix = through.Seq, through.Digest
	return scratch, a, nil
}

type observations struct {
	Observer   string
	OtherViews map[string]string
	Revisions  map[string]int64
}

func (m *match) observe(f *frontier, observer string) (observations, error) {
	detached := match{id: m.id, frontier: *f}
	o := observations{OtherViews: map[string]string{}, Revisions: map[string]int64{}}
	for _, seat := range f.seats {
		r := detached.view(seat)
		data, ok := r.Data.(wire.ViewData)
		if !r.OK || !ok {
			return observations{}, ErrStore
		}
		o.Revisions[seat] = r.Rev
		var err error
		if seat == observer {
			o.Observer, err = wire.Digest(r)
		} else {
			// A guidance or basis change alone cannot witness a private change.
			data.View.Prompts = []wire.Prompt{}
			o.OtherViews[seat], err = wire.Digest(data.View)
		}
		if err != nil {
			return observations{}, ErrStore
		}
	}
	if o.Observer == "" {
		return observations{}, ErrStore
	}
	return o, nil
}

func (m *match) applySample(f *frontier, a *cloneAnchor) (summary ResampleData, effective, witness string, err error) {
	defer func() {
		if recover() != nil {
			summary, effective, witness, err = ResampleData{}, "", "", ErrStore
		}
	}()
	pins := f.engine.Pins()
	original, err := exec.TestStateHash(f.engine)
	if err != nil || original != a.Original {
		return ResampleData{}, "", "", ErrStore
	}
	before, err := m.observe(f, a.Observer)
	if err != nil {
		return ResampleData{}, "", "", ErrStore
	}
	result, err := exec.TestResample(f.engine, a.Observer, a.Seed)
	if err != nil && err.Error() == "UNSUPPORTED" {
		return ResampleData{}, "", "", errUnsupportedSample
	}
	if err != nil || pins != f.engine.Pins() {
		return ResampleData{}, "", "", ErrStore
	}
	hash, err := exec.TestStateHash(f.engine)
	if err != nil {
		return ResampleData{}, "", "", ErrStore
	}
	after, err := m.observe(f, a.Observer)
	if err != nil || before.Observer != after.Observer || !maps.Equal(before.Revisions, after.Revisions) {
		return ResampleData{}, "", "", ErrStore
	}
	changed := !maps.Equal(before.OtherViews, after.OtherViews)
	if !result.AlternativesExist && hash == original && !changed && !result.WitnessedChange && len(result.ChangedPartitions) == 0 {
		return ResampleData{Resampled: result.Resampled, ChangedPartitions: []string{}}, "", "", nil
	}
	if !result.Resampled || !result.AlternativesExist || !result.WitnessedChange || !changed || hash == original || len(result.ChangedPartitions) == 0 {
		return ResampleData{}, "", "", ErrStore
	}
	labels := make(map[string]bool)
	for _, label := range result.ChangedPartitions {
		if !wire.ValidID(label) || labels[label] {
			return ResampleData{}, "", "", ErrStore
		}
		labels[label] = true
	}
	witness, err = wire.Digest(after)
	if err != nil {
		return ResampleData{}, "", "", ErrStore
	}
	// Do not relay game-supplied strings, even syntactically valid ones.
	return ResampleData{Resampled: true, AlternativesExist: true, WitnessedChange: true, ChangedPartitions: []string{"opponent:view"}}, hash, witness, nil
}
