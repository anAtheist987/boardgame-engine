//go:build bge_test

package host

import (
	"encoding/json"
	"slices"

	"bge.invalid/engine/unstable/storage"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

type DigestData struct {
	Seq         int64             `json:"seq"`
	StateHash   string            `json:"stateHash"`
	RNGCounter  int64             `json:"rngCounter"`
	OpenPrompts []wire.Prompt     `json:"openPrompts"`
	ViewHashes  map[string]string `json:"viewHashes"`
}

// TestDigest reads a confirmed, verified frontier. Each success is visible
// at least to its writer. Count each private draw attempt exactly once,
// even if several seats observed the transaction or recovery used a checkpoint.
func (s *Server) TestDigest(id string) (DigestData, error) {
	if !wire.ValidID(id) || !s.enter() {
		return DigestData{}, ErrStore
	}
	defer s.active.Done()
	m := s.slot(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.suspended || m.recover() != "" || m.engine == nil {
		return DigestData{}, ErrStore
	}
	data, _, err := m.digestAfter(0, 0)
	return data, err
}

// digestAfter runs under the match lock. A previous trace supplies only the
// count through an already verified prefix. Collect the current observations
// in setup order and read each success in the new suffix exactly once.
func (m *match) digestAfter(seq, counter int64) (DigestData, *storage.Step, error) {
	data := DigestData{RNGCounter: counter, ViewHashes: make(map[string]string), OpenPrompts: []wire.Prompt{}}
	seen := make(map[int64]int64)
	var head *storage.Step
	for _, seat := range m.seats {
		reply := m.view(seat)
		view, ok := reply.Data.(wire.ViewData)
		if !ok || !reply.OK || data.ViewHashes[seat] != "" {
			return DigestData{}, nil, ErrStore
		}
		hash, err := wire.Digest(view.View)
		if err != nil {
			return DigestData{}, nil, ErrStore
		}
		data.ViewHashes[seat] = hash
		data.OpenPrompts = append(data.OpenPrompts, view.View.Prompts...)
		rows, err := m.log.Rows(seat)
		if err != nil || len(rows) == 0 || int64(len(rows)) != reply.Rev {
			return DigestData{}, nil, ErrStore
		}
		for _, row := range slices.Backward(rows) {
			if row.Seq <= seq {
				break
			}
			if offset, ok := seen[row.Seq]; ok {
				if offset != row.Offset {
					return DigestData{}, nil, ErrStore
				}
				continue
			}
			rec, err := m.log.Read(row.Offset)
			if err != nil || !rec.Result.OK || rec.Step == nil || rec.Step.Seq != row.Seq || rec.Request.Match != m.id {
				return DigestData{}, nil, ErrStore
			}
			if row.Seq == 1 && (rec.Request.Config == nil || !slices.Equal(rec.Request.Config.Seats, m.seats)) {
				return DigestData{}, nil, ErrStore
			}
			var attempts []json.RawMessage
			if json.Unmarshal(rec.Step.Random, &attempts) != nil || attempts == nil || int64(len(attempts)) > wire.MaxInt-data.RNGCounter {
				return DigestData{}, nil, ErrStore
			}
			data.RNGCounter += int64(len(attempts))
			if row.Seq > data.Seq {
				data.Seq = row.Seq
				data.StateHash = rec.Step.StateHash
				head = rec.Step
			}
			seen[row.Seq] = row.Offset
		}
	}
	if head == nil || int64(len(seen)) != data.Seq-seq {
		return DigestData{}, nil, ErrStore
	}
	if a := m.hooks.anchor; a != nil && data.Seq == a.Seq {
		data.StateHash = a.Effective
	}
	if effective, err := exec.TestStateHash(m.engine); err != nil || effective != data.StateHash {
		return DigestData{}, nil, ErrStore
	}
	return data, head, nil
}

type ResampleData struct {
	Resampled         bool     `json:"resampled"`
	AlternativesExist bool     `json:"alternativesExist"`
	WitnessedChange   bool     `json:"witnessedChange"`
	ChangedPartitions []string `json:"changedPartitions"`
}
