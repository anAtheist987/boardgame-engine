package gametest

import (
	"bytes"
	"fmt"
	"slices"

	"bge.invalid/engine/wire"
)

type checkpoint struct {
	count int
	data  []byte
}

func (m *Match) snapshot() checkpoint {
	m.t.Helper()
	b, err := m.engine.Checkpoint()
	if err != nil || len(b) == 0 {
		m.t.Fatal("checkpoint failed")
	}
	return checkpoint{len(m.log.steps), slices.Clone(b)}
}

// Restart opens a fresh match and folds the full journal, without using a cache.
func (m *Match) Restart() *Match {
	m.t.Helper()
	return m.restart(checkpoint{})
}

// RestartFromCheckpoint restores the latest scheduled checkpoint and folds
// the suffix. If none is scheduled, it checkpoints the current position.
func (m *Match) RestartFromCheckpoint() *Match {
	m.t.Helper()
	cp := m.cache
	if cp.count == 0 && !m.suspended && !m.hooks.sampled(len(m.log.steps)) {
		cp = m.snapshot()
	}
	return m.restart(cp)
}

// Fork returns an independent branch at the current position.
func (m *Match) Fork() *Match {
	m.t.Helper()
	return m.RestartFromCheckpoint()
}

func (m *Match) restart(cp checkpoint) *Match {
	m.t.Helper()
	n, err := m.rebuild(cp)
	if err != nil {
		m.t.Fatalf("restart: %v", err)
	}
	if !m.suspended && !n.SamePosition(m) {
		m.t.Fatal("restart changed the checkpoint")
	}
	return n
}

func (m *Match) rebuild(cp checkpoint) (*Match, error) {
	n := &Match{&match{t: m.t, factory: m.factory, settings: m.settings, next: m.next, log: newLog(), hooks: m.hooks.clone()}}
	q := m.log.records[0].request
	e, code := n.open(q)
	if code != "" {
		return nil, fmt.Errorf("open: %s", code)
	}
	n.engine = e
	if cp.count > 0 {
		if cp.count > len(m.log.steps) {
			return nil, fmt.Errorf("invalid checkpoint index")
		}
		if err := e.Restore(slices.Clone(cp.data), *freeze(m.log.steps[cp.count-1])); err != nil {
			return nil, err
		}
		after, err := e.Checkpoint()
		if err != nil || !bytes.Equal(after, cp.data) {
			return nil, fmt.Errorf("restore diverged at %d", cp.count)
		}
		// An on-demand image belongs only to this restore. Keeping it as a
		// scheduled checkpoint would silently stop testing later frontiers.
		if n.settings.every > 0 && cp.count%n.settings.every == 0 {
			n.cache = cp
		}
	}
	for i, rec := range m.log.records {
		n.log.add(rec)
		if rec.step == nil || len(n.log.steps) <= cp.count {
			continue
		}
		reply, err := wire.DecodeResponse(rec.reply)
		if err != nil {
			return nil, err
		}
		if err = e.Replay(rec.request, reply, freeze(rec.step)); err != nil {
			return nil, fmt.Errorf("record %d: %w", i, err)
		}
		if err = n.hooks.reapply(n); err != nil {
			return nil, err
		}
		if every := n.settings.every; every > 0 && len(n.log.steps)%every == 0 && !n.hooks.sampled(len(n.log.steps)) {
			n.cache = n.snapshot()
		}
	}
	return n, nil
}
