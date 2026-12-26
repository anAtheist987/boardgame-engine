//go:build bge_test

package host

import (
	"crypto/rand"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/storage"
)

type hooks struct {
	fixed        *[32]byte
	canaryPrefix string
}

// TestSetup belongs to a single disposable host. No wire or environment
// parsing lives here. The driver calls it before dispatch.
func (s *Server) TestSetup(seed *[32]byte, canaryPrefix string) {
	s.hooks = hooks{canaryPrefix: canaryPrefix}
	if seed != nil {
		fixed := *seed
		s.hooks.fixed = &fixed
	}
}

func (s *Server) TestGames() []string { return s.Games() }

func checkpointFault(point string) bool {
	return point == "checkpoint" || point == "cache-write" || point == "cache-replace"
}

// TestValidCrashPoint lets the driver reject unknown controls before opening a store.
func TestValidCrashPoint(point string) bool {
	switch point {
	case "append", "synced", "before-append", "written", "marker-write", "marked", "head-write", "head-replace":
		return true
	}
	return checkpointFault(point)
}

// TestCrashAt arms one disposable match under both locks. Only a fresh
// successful append drives checkpoint and index faults.
func (s *Server) TestCrashAt(id, point string) error {
	if !wire.ValidID(id) || !TestValidCrashPoint(point) {
		return storage.ErrInvalid
	}
	if !s.enter() {
		return ErrStore
	}
	defer s.active.Done()
	m := s.slot(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	force := checkpointFault(point)
	if m.suspended || m.recover() != "" || (force && !m.hooks.canCheckpoint()) {
		return ErrStore
	}
	if m.log.TestCrashAt(point) != nil {
		return ErrStore
	}
	m.hooks.force = force
	return nil
}

type matchHooks struct {
	twin     *TestTwin
	through  int64
	force    bool
	sampling bool
	anchor   *cloneAnchor
	trace    traceCache
}

func (h matchHooks) canCheckpoint() bool { return h.anchor == nil }
func (h matchHooks) due(seq int64) bool  { return h.canCheckpoint() && (h.force || seq%32 == 0) }

func (s *Server) TestCheckpoint(id string) error {
	if !wire.ValidID(id) || !s.enter() {
		return ErrStore
	}
	defer s.active.Done()
	m := s.slot(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.checkpoint()
}

func (s *Server) seed() (seed [32]byte) {
	if s.hooks.fixed != nil {
		return *s.hooks.fixed
	}
	rand.Read(seed[:])
	return seed
}
