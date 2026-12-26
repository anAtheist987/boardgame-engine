//go:build bge_test

package host

import (
	"maps"
	"os"
	"path/filepath"

	"bge.invalid/engine/unstable/storage"
	"bge.invalid/engine/kernel/wire"
)

// TraceData describes the latest confirmed success, independent of which
// client request preceded capture. Only the private test harness receives it.
type TraceData struct {
	Seq             int64             `json:"seq"`
	RNGCounter      int64             `json:"rngCounter"`
	StateHash       string            `json:"stateHash"`
	ViewHashes      map[string]string `json:"viewHashes"`
	DecisionsDigest string            `json:"decisionsDigest"`
	RNGTraceDigest  string            `json:"rngTraceDigest"`
	EventDigests    map[string]string `json:"eventDigests"`
}

func (d TraceData) clone() TraceData {
	d.ViewHashes = maps.Clone(d.ViewHashes)
	d.EventDigests = maps.Clone(d.EventDigests)
	return d
}

type traceCache struct {
	generation <-chan struct{}
	data       TraceData
}

// TestTrace runs on an existing disposable store. Keep recovery, reads and
// capture under one match lock, including in a long-lived operator session.
func (s *Server) TestTrace(id string) (out TraceData, err error) {
	if !wire.ValidID(id) || !s.enter() {
		return TraceData{}, ErrStore
	}
	defer s.active.Done()
	m := s.slot(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	defer func() {
		if recover() != nil {
			out, err = TraceData{}, ErrStore
		}
	}()
	if m.suspended || m.fault != "" || (m.log == nil && !m.completeJournal()) || m.recover() != "" || m.engine == nil {
		return TraceData{}, ErrStore
	}
	// notify replaces changed only after publication or suspension. Sampling
	// explicitly drops the cache even though it preserves the sequence.
	cache := &m.hooks.trace
	if cache.generation != m.changed {
		data, head, err := m.digestAfter(cache.data.Seq, cache.data.RNGCounter)
		if err != nil {
			return TraceData{}, ErrStore
		}
		trace, err := traceFromHead(data, head, m.seats)
		if err != nil {
			return TraceData{}, ErrStore
		}
		*cache = traceCache{generation: m.changed, data: trace}
	}
	return cache.data.clone(), nil
}

// S would create absent files or quarantine a torn tail during normal Open.
// Refuse those cases before asking S to verify the chain and replay.
func (m *match) completeJournal() bool {
	info, err := os.Lstat(m.dir)
	if err != nil || !info.IsDir() {
		return false
	}
	for _, name := range []string{"rules.lock", "rules.jsonl"} {
		fi, err := os.Lstat(filepath.Join(m.dir, name))
		if err != nil || !fi.Mode().IsRegular() {
			return false
		}
	}
	f, err := os.Open(filepath.Join(m.dir, "rules.jsonl"))
	if err != nil {
		return false
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || stat.Size() == 0 {
		return false
	}
	var last [1]byte
	_, err = f.ReadAt(last[:], stat.Size()-1)
	return err == nil && last[0] == '\n'
}

func traceFromHead(d DigestData, head *storage.Step, seats []string) (TraceData, error) {
	if head == nil || head.Seq != d.Seq || d.Seq < 1 || d.RNGCounter < 0 || d.StateHash == "" ||
		len(head.Random) == 0 || head.Random[0] != '[' || len(head.Batches) == 0 || len(d.ViewHashes) != len(seats) || d.OpenPrompts == nil {
		return TraceData{}, ErrStore
	}
	decisions, err := wire.Digest(d.OpenPrompts)
	if err != nil {
		return TraceData{}, ErrStore
	}
	// digestAfter checked that Random is an array. RawMessage preserves all
	// attempt fields and their order without a float or string conversion.
	random, err := wire.Digest(head.Random)
	if err != nil {
		return TraceData{}, ErrStore
	}
	events := make(map[string]string, len(seats))
	present := 0
	for _, seat := range seats {
		if d.ViewHashes[seat] == "" || events[seat] != "" {
			return TraceData{}, ErrStore
		}
		batch, ok := head.Batches[seat]
		if !ok {
			if head.Seq == 1 {
				return TraceData{}, ErrStore
			}
			batch = []wire.VisibleEvent{}
		} else {
			if len(batch) == 0 {
				return TraceData{}, ErrStore
			}
			present++
		}
		events[seat], err = wire.Digest(batch)
		if err != nil {
			return TraceData{}, ErrStore
		}
	}
	if present != len(head.Batches) {
		return TraceData{}, ErrStore
	}
	return TraceData{Seq: d.Seq, RNGCounter: d.RNGCounter, StateHash: d.StateHash, ViewHashes: d.ViewHashes,
		DecisionsDigest: decisions, RNGTraceDigest: random, EventDigests: events}, nil
}
