package table

import (
	"maps"
	"slices"

	"bge.invalid/engine/kernel/wire"
)

// HandleLocked handles only table traffic. Base contributes authorized
// guidance, never a game payload, receipt, replay flag or rejection.
func (s *Service) HandleLocked(g *Grant, r wire.Request, base wire.Response) wire.Response {
	if r.Cmd != "table" {
		return wire.Failure("USAGE")
	}
	r, code := checked(r)
	if code != "" {
		return wire.Failure(code)
	}
	if code = s.AuthorizeLocked(g, r); code != "" {
		return wire.Failure(code)
	}
	b := g.binding
	rm := s.state.Rooms[r.Channel]
	out := wire.Response{V: wire.Version, OK: true, Rev: base.Rev, Now: base.Now, Next: base.Next, Links: base.Links}
	st := s.state.seat(b.Seat)
	switch r.Op {
	case "status":
		now := s.last // same instant as the authorization check
		s.expire(now)
		out.Data = wire.StatusData{
			LeaseMs: s.remaining(b.Seat, now), Delegated: s.delegated(b.Seat),
			Policy: copyPolicy(st.Policy), Channels: s.channels(b, st),
		}
	case "inbox":
		out.Data = rm.inbox(*r.After)
	default:
		result := s.write(g, r, st, rm.Generation, out)
		if result.ExitCode() == wire.ExitRejected {
			result.Rev, result.Now, result.Next, result.Links = out.Rev, out.Now, out.Next, out.Links
		}
		return result
	}
	return out
}

func copyPolicy(p wire.Policy) wire.Policy {
	p.Overrides = maps.Clone(p.Overrides)
	p.Orders = slices.Clone(p.Orders)
	return p
}

func (s *Service) write(g *Grant, r wire.Request, st seat, generation int64, out wire.Response) wire.Response {
	digest, err := wire.Digest(r)
	if err != nil {
		return wire.Failure("USAGE")
	}
	if old, found := st.Results[r.CommandID]; found {
		if old.Digest != digest {
			return wire.Failure("ID_REUSE")
		}
		if old.Room != generation {
			return wire.Failure(denied)
		}
		replay, err := wire.DecodeResponse(old.Reply)
		if err != nil {
			return wire.Failure(fault)
		}
		replay.Replayed = true
		return replay
	}

	// Build a detached candidate. No room, allowance, policy, lease, grant
	// or dedupe change is published until SaveSync succeeds.
	next := s.state
	ack := wire.Ack{CommandID: r.CommandID}
	switch r.Op {
	case "activity":
		st.Activity = true
		out.Data = wire.ActivityData{LeaseMs: lease.Milliseconds(), Ack: ack}
	case "configure":
		if !s.catalog.accepts(*r.Policy) {
			return wire.Failure("USAGE")
		}
		st.Policy = *r.Policy
		out.Data = wire.ConfigureData{Policy: copyPolicy(st.Policy), Ack: ack}
	case "revoke":
		st.Policy.Enabled = false
		out.Data = wire.RevokeData{Ack: ack}
	case "send":
		if g.binding.Role == Delegate && !s.grants[g] {
			return wire.Failure(confirm)
		}
		data, code := next.send(r, &st, g.binding.Role)
		if code != "" {
			return wire.Failure(code)
		}
		out.Data = data
	default:
		return wire.Failure("USAGE")
	}

	packet, err := wire.Canonical(out)
	if err != nil {
		return wire.Failure("INTERNAL")
	}
	st.Results = maps.Clone(st.Results)
	st.Results[r.CommandID] = record{Digest: digest, Room: generation, Reply: packet}
	next.Seats = maps.Clone(next.Seats)
	next.Seats[r.Seat] = st
	if code := s.save(next, g); code != "" {
		return wire.Failure(code)
	}
	if r.Op != "send" {
		s.retireDelegates(g, r)
	}
	if r.Op == "activity" {
		s.leases[r.Seat] = s.now().Add(lease)
	}
	return out
}
