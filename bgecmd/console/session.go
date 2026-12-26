package console

import (
	"context"
	"crypto/rand"
	"time"

	"bge.invalid/engine/host"
	"bge.invalid/engine/seat/launcher"
	"bge.invalid/engine/wire"
)

type binding struct {
	seat string
	role host.Role
	live *host.Relay
	dir  string // Human workdir only. The launcher owns delegate workdirs.
}

type session struct {
	*plan
	host     *host.Operator
	bindings []binding
	restore  map[string]wire.Policy
	resumed  bool
}

// The creator and policy grants are short-lived and never reach a relay.
func (s *session) principal(seat string, create bool) (*host.Grant, string) {
	return s.host.Grant(host.Binding{
		Match: s.create.Match, Seat: seat, Role: host.Principal, Create: create,
	}, time.Minute)
}

func (s *session) openMatch(ctx context.Context) string {
	g, code := s.principal(s.create.Seat, true)
	if code != "" {
		return code
	}
	defer s.host.Revoke(g)
	call := g.Do
	r := call(ctx, s.create)
	if !r.OK && r.Reject.Code != "EXISTS" {
		return r.Reject.Code
	}
	if !r.OK || r.Replayed {
		// Recovery already checked game and configuration. Require a fresh
		// authorized view before making any change to the table.
		view := call(ctx, wire.Request{V: 1, Cmd: "view", Match: s.create.Match, Seat: s.create.Seat})
		if !view.OK {
			return view.Reject.Code
		}
		s.resumed = true
	}
	return ""
}

func (s *session) configure(ctx context.Context, seat string, restore *wire.Policy) string {
	g, code := s.principal(seat, false)
	if code != "" {
		return code
	}
	defer s.host.Revoke(g)
	call := g.Do
	req := wire.Request{V: 1, Cmd: "table", Match: s.create.Match, Seat: seat, Op: "status"}
	if restore == nil {
		r := call(ctx, req)
		if !r.OK {
			return r.Reject.Code
		}
		status, ok := r.Data.(wire.StatusData)
		if !ok {
			return "INTERNAL"
		}
		if status.LeaseMs != 0 {
			return "LEASE_HELD"
		}
		if status.Policy.Enabled {
			return ""
		}
		// An explicit agent assignment authorizes autonomous play for a
		// default seat. Preserve previously configured limits and orders.
		policy := status.Policy
		policy.Enabled = true
		if policy.Level == "L2" && len(policy.Orders) == 0 && len(policy.Overrides) == 0 {
			policy.Level = "L0"
		}
		s.restore[seat] = status.Policy
		req.Policy = &policy
	} else {
		req.Policy = restore
	}
	req.Op, req.CommandID = "configure", rand.Text()
	if r := call(ctx, req); !r.OK {
		return r.Reject.Code
	}
	return ""
}

func (s *session) start(ctx context.Context) string {
	if code := s.openMatch(ctx); code != "" {
		return code
	}
	s.restore = make(map[string]wire.Policy)
	for _, seat := range s.create.Config.Seats {
		if s.roles[seat] == host.Delegate {
			if code := s.configure(ctx, seat, nil); code != "" {
				return code
			}
		}
	}
	// Stage the human bindings before starting any foreground processes.
	// Don't publish instructions until the last launch has succeeded.
	for _, role := range []host.Role{host.Principal, host.Delegate} {
		for _, seat := range s.create.Config.Seats {
			if s.roles[seat] != role {
				continue
			}
			var harness *launcher.Harness
			if role == host.Delegate {
				harness = &s.harness
			}
			req := host.Binding{Match: s.create.Match, Seat: seat, Role: role}
			live, code := s.host.Bind(ctx, req, s.ttl, harness)
			if code != "" {
				return code
			}
			s.bindings = append(s.bindings, binding{seat: seat, role: role, live: live})
			if role == host.Principal {
				if err := s.bindings[len(s.bindings)-1].provision(); err != nil {
					return "INTERNAL"
				}
			}
		}
	}
	// An early seat can expire or lose its child while another starts.
	// Never advertise a roster we already know to be incomplete.
	for _, b := range s.bindings {
		select {
		case <-b.live.Done():
			return "INTERNAL"
		default:
		}
	}
	return ""
}

// All callers cancel every relay before joining any one child. Keep the
// store locked through retirement and restoration, even on partial startup.
func (s *session) close() string {
	code := ""
	for i := range s.bindings {
		b := &s.bindings[i]
		if b.live.Close() != nil {
			code = "INTERNAL"
		}
		if b.remove() != nil {
			code = "INTERNAL"
		}
	}
	for seat, policy := range s.restore {
		if result := s.configure(context.Background(), seat, &policy); result != "" {
			code = result
		}
	}
	if s.host.Close() != nil {
		code = "STORE_FAULT"
	}
	return code
}
