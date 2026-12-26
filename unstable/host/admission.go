package host

import (
	"os"
	"slices"
	"time"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/host/tablestore"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
)

// Grant is for the trusted operator. A match's private table starts once,
// under the very same mutex used for the journal and dispatch.
func (s *Server) Grant(b table.Binding, ttl time.Duration) (*table.Grant, string) {
	if !wire.ValidID(b.Match) || !wire.ValidID(b.Seat) || !s.enter() {
		return nil, "NOT_YOURS"
	}
	defer s.active.Done()
	m := s.slot(b.Match)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.suspended {
		return nil, "STORE_FAULT"
	}
	if m.table == nil {
		if os.MkdirAll(m.dir, 0700) != nil {
			return nil, "STORE_FAULT"
		}
		store, err := tablestore.Open(m.dir)
		if err != nil {
			return nil, "STORE_FAULT"
		}
		service, err := table.Open(table.Config{Match: b.Match, Store: store})
		if err != nil {
			return nil, "STORE_FAULT"
		}
		m.table = service
	}
	g, code := m.table.GrantLocked(b, ttl)
	if code == "" {
		m.register(g)
	}
	return g, code
}

// Advise is a trusted provisioning operation, never a wire option. The
// consenting principal is pinned for the entire lifetime of this endpoint.
func (s *Server) Advise(owner *table.Grant, ttl time.Duration) (*table.Grant, string) {
	if owner == nil || owner.Binding().Role != table.Principal || !s.enter() {
		return nil, "NOT_YOURS"
	}
	defer s.active.Done()
	b := owner.Binding()
	m := s.slot(b.Match)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.suspended || m.authorize(owner, wire.Request{V: 1, Cmd: "view", Match: b.Match, Seat: b.Seat}) != "" ||
		m.recover() != "" || !slices.Contains(m.seats, b.Seat) {
		return nil, "NOT_YOURS"
	}
	g, code := m.table.AdviceLocked(owner, ttl, m.engine.Pins())
	if code == "" {
		m.register(g)
	}
	return g, code
}

func (m *match) register(g *table.Grant) {
	if m.grants == nil {
		m.grants = make(map[*table.Grant]struct{})
	}
	for old := range m.grants {
		select {
		case <-old.Done():
			delete(m.grants, old)
		default:
		}
	}
	m.grants[g] = struct{}{}
}

func (s *Server) Revoke(g *table.Grant) {
	if g == nil || !s.enter() {
		return
	}
	defer s.active.Done()
	m := s.slot(g.Binding().Match)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.grants[g]; ok {
		m.table.RevokeLocked(g)
		delete(m.grants, g)
	}
}

// Channels replaces all currently open rooms under the match lock.
func (s *Server) Channels(id string, rooms []wire.Channel) string {
	if !wire.ValidID(id) || !s.enter() {
		return "NOT_YOURS"
	}
	defer s.active.Done()
	m := s.slot(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.table == nil {
		return "NOT_YOURS"
	}
	if m.suspended {
		return "STORE_FAULT"
	}
	return m.table.ChannelsLocked(rooms)
}

func (m *match) authorize(g *table.Grant, r wire.Request) string {
	if _, ok := m.grants[g]; !ok {
		return "NOT_YOURS"
	}
	return m.table.AuthorizeLocked(g, r)
}

func (m *match) handleTable(g *table.Grant, r wire.Request) wire.Response {
	var base wire.Response
	if m.engine != nil {
		view := m.view(r.Seat)
		if !view.OK {
			return view
		}
		base = wire.Response{Rev: view.Rev, Now: view.Now, Next: view.Next, Links: view.Links}
	}
	response := m.table.HandleLocked(g, r, base)
	if !transport.Matches(r, response) && r.IsWrite() {
		m.suspend()
		return wire.Failure("OUTCOME_UNKNOWN")
	}
	if response.Reject != nil && response.Reject.Code == "OUTCOME_UNKNOWN" {
		m.suspend()
	}
	return response
}
