package host

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"slices"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/host/tablestore"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
)

// One private slot per seat, separate from rules and table snapshots.
// Reuse the synced, checksummed snapshot format. Never persist an approval,
// policy, key or credential. The stored command is for lookup only.
func (m *match) confirmationSlot(seat string) (*tablestore.Store, *wire.Request, error) {
	dir := filepath.Join(m.dir, fmt.Sprintf("confirmation-%x", sha256.Sum256([]byte(seat))))
	if err := ensureConfirmationDir(dir); err != nil {
		return nil, nil, ErrStore
	}
	store, err := tablestore.Open(dir)
	if err != nil {
		return nil, nil, ErrStore
	}
	data, err := store.Load()
	if err != nil {
		return nil, nil, ErrStore
	}
	if data == nil || bytes.Equal(data, []byte("null")) {
		return store, nil, nil
	}
	q, err := wire.DecodeRequest(data)
	if err != nil || q.Match != m.id || q.Seat != seat || q.Cmd != "commit" && q.Cmd != "draft" {
		return nil, nil, ErrStore
	}
	return store, &q, nil
}

// Stage under the same match lock as lookup and publication. A later key
// cannot replace an unresolved attempt, even on another connection.
func (m *match) stageConfirmation(q wire.Request) (*tablestore.Store, string) {
	store, prior, err := m.confirmationSlot(q.Seat)
	if err != nil {
		return nil, "STORE_FAULT"
	}
	if prior != nil {
		return nil, "OUTCOME_UNKNOWN"
	}
	packet, err := wire.Canonical(q)
	if err != nil || store.SaveSync(packet) != nil {
		return nil, "STORE_FAULT"
	}
	return store, ""
}

// ReconcileConfirmation is private to the operator. A fresh principal can
// inspect the saved command after restart, never issue it. A nonempty ack
// clears only a verified result for that exact command. Neither a fault nor
// an ID collision is evidence that nothing happened.
func (s *Server) ReconcileConfirmation(owner *table.Grant, ack string) (id string, receipt *wire.CommitReceipt, code string) {
	if owner == nil || owner.Binding().Role != table.Principal || !s.enter() {
		return "", nil, "NOT_YOURS"
	}
	defer s.active.Done()
	b := owner.Binding()
	m := s.slot(b.Match)
	m.mu.Lock()
	defer m.mu.Unlock()
	v := wire.Request{V: 1, Cmd: "view", Match: b.Match, Seat: b.Seat}
	if m.authorize(owner, v) != "" {
		return "", nil, "NOT_YOURS"
	}
	if m.suspended || m.recover() != "" {
		return "", nil, "OUTCOME_UNKNOWN"
	}
	if m.engine == nil || !slices.Contains(m.seats, b.Seat) || m.authorize(owner, v) != "" {
		return "", nil, "NOT_YOURS"
	}
	store, q, err := m.confirmationSlot(b.Seat)
	if err != nil {
		return "", nil, "OUTCOME_UNKNOWN"
	}
	if q == nil {
		return "", nil, "NO_PENDING"
	}
	if m.authorize(owner, *q) != "" {
		return "", nil, "NOT_YOURS"
	}
	if ack != "" && ack != q.CommandID {
		return "", nil, "OUTCOME_UNKNOWN"
	}
	r, found, err := m.log.Lookup(*q)
	if err != nil || found && (!r.Replayed || !transport.Matches(*q, r)) {
		return "", nil, "OUTCOME_UNKNOWN"
	}
	if m.authorize(owner, *q) != "" {
		return "", nil, "NOT_YOURS"
	}
	if ack != "" && store.SaveSync([]byte("null")) != nil {
		return "", nil, "OUTCOME_UNKNOWN"
	}
	if found && r.OK {
		return q.CommandID, r.Receipt, "DONE"
	}
	return q.CommandID, nil, "NOT_DONE"
}
