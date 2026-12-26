package host

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/storage"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
)

type match struct {
	mu        sync.Mutex
	changed   chan struct{}
	suspended bool
	id, dir   string
	table     *table.Service
	grants    map[*table.Grant]struct{}
	log       *storage.Store
	frontier
	games map[string]exec.Factory
	fault string
	hooks matchHooks
}

func (s *Server) slot(id string) *match {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.matches[id] == nil {
		// Case-sensitive IDs, including colons and Windows device names,
		// never become filesystem path components.
		dir := filepath.Join(s.dir, fmt.Sprintf("match-%x", sha256.Sum256([]byte(id))))
		s.matches[id] = &match{changed: make(chan struct{}), id: id, dir: dir, games: s.registry.games}
	}
	return s.matches[id]
}

func (m *match) close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for g := range m.grants {
		m.table.RevokeLocked(g)
	}
	if m.log != nil {
		if m.suspended || m.fault != "" {
			return m.log.Abort()
		}
		// Automatic saves require a confirmed sequence. Opaque engines
		// without one keep their explicit and periodic checkpoints.
		if e, ok := m.engine.(interface{ ConfirmedSeq() int64 }); ok && m.hooks.canCheckpoint() {
			_ = m.log.SaveHead(e.ConfirmedSeq(), m.engine.Checkpoint)
		}
		return m.log.Close()
	}
	return nil
}

func (m *match) notify() {
	close(m.changed)
	m.changed = make(chan struct{})
}

// Handler binds a private upstream to one grant. The caller cannot supply
// identity, projection or privilege in a wire field.
func (s *Server) Handler(g *table.Grant) transport.Handler {
	if g == nil {
		return func(context.Context, wire.Request) wire.Response { return wire.Failure("NOT_YOURS") }
	}
	b := g.Binding()
	return func(ctx context.Context, r wire.Request) wire.Response {
		if !s.enter() {
			return wire.Failure("NOT_YOURS")
		}
		defer s.active.Done()
		// Direct operator calls obey the same schema and default expansion as
		// stream requests. Also detach the command from caller-owned slices.
		packet, err := wire.Canonical(r)
		if err != nil {
			return wire.Failure("USAGE")
		}
		r, err = wire.DecodeRequest(packet)
		if err != nil {
			return wire.Failure(wire.ErrorCode(err))
		}
		if r.Cmd != "rule" && r.Cmd != "doctor" && (r.Match != b.Match || r.Seat != b.Seat) {
			return wire.Failure("NOT_YOURS")
		}
		return s.slot(b.Match).run(ctx, s, g, r, nil)
	}
}

func (m *match) run(ctx context.Context, s *Server, g *table.Grant, r wire.Request, guard *attempt) (out wire.Response) {
	role := g.Binding().Role
	deadline := time.Now().Add(time.Duration(r.Timeout) * time.Millisecond)
	m.mu.Lock()
	defer m.mu.Unlock()
	if g.AdviceOnly() {
		defer func() {
			// Catalog loading and a provider read can outlast consent.
			if ctx.Err() != nil || m.authorize(g, r) != "" {
				out = wire.Failure("NOT_YOURS")
			}
		}()
	}
	defer func() {
		if recover() != nil {
			out = wire.Failure("INTERNAL")
			if r.IsWrite() {
				m.suspend()
				out = wire.Failure("OUTCOME_UNKNOWN")
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return wire.Failure("INTERNAL")
		case <-s.done:
			return wire.Failure("NOT_YOURS")
		default:
		}
		if code := m.authorize(g, r); code != "" {
			return wire.Failure(code)
		}
		if m.suspended {
			return wire.Failure("STORE_FAULT")
		}
		if code := m.recover(); code != "" {
			return wire.Failure(code)
		}
		if code := m.authorize(g, r); code != "" {
			return wire.Failure(code)
		}
		if r.Cmd == "rule" || r.Cmd == "doctor" {
			return s.catalog(r, m)
		}
		// v0 has only private seat projections. Never project a private
		// player view or replay to a public observer or referee.
		if role != table.Principal && role != table.Delegate || m.engine != nil && !slices.Contains(m.seats, r.Seat) {
			return wire.Failure("NOT_YOURS")
		}
		if r.Cmd == "table" {
			return m.handleTable(g, r)
		}
		if r.IsWrite() {
			return m.write(s, g, r, guard)
		}
		if m.engine == nil {
			return wire.Failure("NOT_YOURS")
		}
		if r.Cmd == "why" {
			return s.why(m, r)
		}
		if r.Cmd != "wait" {
			reply := m.read(r)
			if r.Cmd == "view" && reply.OK {
				m.table.RecordViewLocked(g, reply.Data.(wire.ViewData))
			}
			return reply
		}
		// Take the channel and the caller's visible view from the same
		// snapshot. Hidden changes cannot complete or reset a wait.
		ready, code := m.engine.Ready(r.Seat, r.After)
		if code != "" {
			return wire.Failure(code)
		}
		left := time.Until(deadline)
		if ready || left <= 0 {
			reply := m.read(r)
			if !reply.OK {
				return reply
			}
			data := reply.Data.(wire.WaitData)
			data.TimedOut = !ready
			reply.Data = data
			return reply
		}
		wake := m.changed
		retired := g.Done()
		left = min(left, time.Until(g.Expires()))
		m.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-s.done:
		case <-retired:
		case <-wake:
		case <-time.After(left):
		}
		m.mu.Lock()
	}
}

func (m *match) suspend() {
	m.suspended = true
	m.notify()
}
