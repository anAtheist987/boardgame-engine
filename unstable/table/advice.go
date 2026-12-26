package table

import (
	"strings"
	"sync/atomic"
	"time"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

// AdviceLocked issues a new read-only generation tied to this exact principal.
// Neither a lease nor a phase override can change what this grant allows.
func (s *Service) AdviceLocked(owner *Grant, ttl time.Duration, pins kernel.Versions) (*Grant, string) {
	if !s.live(owner) || owner.binding.Role != Principal || ttl <= 0 || s.frozen ||
		!s.state.Seats[owner.binding.Seat].Policy.Enabled {
		return nil, denied
	}
	s.expire(s.last)
	until := s.last.Add(ttl)
	if owner.expires.Before(until) {
		until = owner.expires
	}
	b := Binding{Match: owner.binding.Match, Seat: owner.binding.Seat, Role: Delegate}
	g := &Grant{binding: b, expires: until, done: make(chan struct{}), owner: owner, pins: pins, advice: &adviceState{}}
	s.grants[g] = false
	return g, ""
}

// AdviceAllows is the closed subset of decoded requests checked at both
// boundaries. In particular a control kind on an ordinary basis is no escape.
func AdviceAllows(match, seat string, r wire.Request) bool {
	if r.Cmd == "rule" {
		return r.Match == "" && r.Seat == ""
	}
	if r.Match != match || r.Seat != seat {
		return false
	}
	switch r.Cmd {
	case "view", "why":
		return true
	case "expand", "preview":
		if strings.HasPrefix(r.Basis, "ctl.") {
			return false
		}
		kind := ""
		if r.Action != nil {
			kind = r.Action.Kind
		} else if len(r.Path) != 0 && len(r.Path[0].IDs) != 0 {
			kind = r.Path[0].IDs[0]
		}
		return kind != "amend" && kind != "undo"
	}
	return false
}

type adviceState struct {
	key  atomic.Pointer[keyPress]
	view atomic.Pointer[string]
}

// RecordViewLocked binds only the projection delivered to this grant.
func (s *Service) RecordViewLocked(g *Grant, data wire.ViewData) {
	s.ViewedLocked(g)
	if g.AdviceOnly() && s.grants[g] {
		hash, err := wire.Digest(data)
		if err != nil {
			g.advice.view.Store(nil)
			return
		}
		g.advice.view.Store(&hash)
	}
}

// AdviceView returns only the digest of the last host-projected seat view.
// This also pins trusted direct callers that have no separate client cache.
func (g *Grant) AdviceView() string {
	if g.advice != nil {
		if d := g.advice.view.Load(); d != nil {
			return *d
		}
	}
	return ""
}

type keyPress struct {
	id    string
	bound atomic.Pointer[keyBinding]
}

type keyBinding struct {
	advice           *Grant
	proposal, packet string
	spent            atomic.Bool
}

// BindKey reserves this principal activity for one exact offer and command
// digest. Approve runs outside the match lock. Siblings and identical
// re-seals cannot split the spend. Later activity still invalidates the key
// in CheckAdviceLocked before any write.
func (g *Grant) BindKey(owner *Grant, key, proposal, packet string) func() bool {
	if g == nil || !g.Advises(owner) {
		return nil
	}
	press := g.advice.key.Load()
	if press == nil || press.id != key || proposal == "" || packet == "" {
		return nil
	}
	b := &keyBinding{advice: g, proposal: proposal, packet: packet}
	if !press.bound.CompareAndSwap(nil, b) {
		b = press.bound.Load()
		if b.advice != g || b.proposal != proposal || b.packet != packet {
			return nil
		}
	}
	return func() bool { return !b.spent.Swap(true) }
}

// SpendKeyLocked closes the key across all advice connections of the same
// principal. Called under the lock even when fresh preparation fails.
func (s *Service) SpendKeyLocked(owner *Grant, key string) {
	for g := range s.grants {
		if !g.Advises(owner) {
			continue
		}
		if current := g.advice.key.Load(); current != nil && current.id == key {
			g.advice.key.Store(nil)
		}
	}
}

// CheckAdviceLocked supplements principal admission for a fresh confirmation.
// Policy replacement revokes even an identical generation. A later human
// input supersedes the key, including while a re-preview is in flight.
func (s *Service) CheckAdviceLocked(owner, g *Grant, key, policy string, r wire.Request, preview *wire.PreviewData) string {
	if r.Action == nil || !s.live(owner) || !s.live(g) || g.owner != owner || r.Match != g.binding.Match ||
		r.Seat != g.binding.Seat || !s.grants[g] || s.frozen {
		return denied
	}
	press := g.advice.key.Load()
	p := s.state.Seats[r.Seat].Policy
	if digest, err := wire.Digest(p); err != nil || digest != policy || !p.Enabled ||
		key == "" || press == nil || press.id != key || s.remaining(r.Seat, s.last) == 0 {
		return confirm
	}
	if preview != nil {
		return CheckAdviceOrders(p, *r.Action, *preview)
	}
	return ""
}

// CheckAdviceOrders also runs on the trusted screen. A prefix can refute
// an event predicate, but cannot prove it past a stop.
func CheckAdviceOrders(p wire.Policy, action wire.Action, preview wire.PreviewData) string {
	for _, o := range p.Orders {
		if o.Kind == action.Kind {
			if code := evaluate(o, action.Path, &preview); code != "" {
				return code
			}
		}
	}
	return ""
}
