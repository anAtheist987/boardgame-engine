// Package table governs live admission and private channels. The host holds
// its exclusive match lock through every Locked call and game publication.
package table

import (
	"strings"
	"time"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

type Role string

const (
	Principal Role = "principal"
	Delegate  Role = "delegate"
	Observer  Role = "observer"
	Referee   Role = "referee"

	denied  = "NOT_YOURS"
	confirm = "CONFIRM_REQUIRED"
	blocked = "ORDER_BLOCKED"
	fault   = "STORE_FAULT"
	lease   = 15 * time.Second
)

type Binding struct {
	Match, Seat string
	Role        Role
	Create      bool // creation capability on a principal
	TrustedSend bool // validated driver only, never a delegate shell
}

// Grant is an in-process capability. Its exact address must be registered
// with this instance. The accessors are safe outside the match lock.
type Grant struct {
	binding Binding
	expires time.Time
	done    chan struct{}
	pins    kernel.Versions // immutable title and match pins of an advice grant
	owner   *Grant          // immutable, present only for advice
	advice  *adviceState
}

func (g *Grant) Binding() Binding      { return g.binding }
func (g *Grant) Expires() time.Time    { return g.expires }
func (g *Grant) Done() <-chan struct{} { return g.done }

func (g *Grant) AdviceGame() string          { return g.pins.Game }
func (g *Grant) AdvicePins() kernel.Versions { return g.pins }
func (g *Grant) AdviceOnly() bool            { return g.owner != nil }

// Advises checks identity without exposing the principal capability.
func (g *Grant) Advises(owner *Grant) bool { return owner != nil && g.owner == owner }

func (s *Service) now() time.Time {
	if n := s.clock(); n.After(s.last) {
		s.last = n
	}
	return s.last
}

func (s *Service) remaining(seat string, now time.Time) int64 {
	until := s.leases[seat]
	if s.protected.After(until) {
		until = s.protected
	}
	if !until.After(now) {
		return 0
	}
	return (until.Sub(now) + time.Millisecond - 1).Milliseconds()
}

// GrantLocked is only for trusted operator provisioning, never wire input.
func (s *Service) GrantLocked(b Binding, ttl time.Duration) (*Grant, string) {
	if b.Match != s.state.Match || !validID(b.Seat) || ttl <= 0 || b.Create && b.Role != Principal {
		return nil, denied
	}
	if s.frozen {
		return nil, fault
	}
	now := s.now()
	switch b.Role {
	case Principal, Observer, Referee:
	case Delegate:
		if s.remaining(b.Seat, now) != 0 {
			return nil, "LEASE_HELD"
		}
		if !s.state.Seats[b.Seat].Policy.Enabled {
			return nil, denied
		}
	default:
		return nil, denied
	}
	s.expire(now)
	g := &Grant{binding: b, expires: now.Add(ttl), done: make(chan struct{})}
	s.grants[g] = false
	return g, ""
}

func (s *Service) RevokeLocked(g *Grant) {
	if _, found := s.grants[g]; found {
		delete(s.grants, g)
		close(g.done)
		if g.binding.Role == Principal {
			for child := range s.grants {
				if child.owner == g {
					s.RevokeLocked(child)
				}
			}
		}
	}
}

func (s *Service) expire(now time.Time) {
	for g := range s.grants {
		if !now.Before(g.expires) {
			s.RevokeLocked(g)
		}
	}
}

func (s *Service) delegated(seat string) bool {
	for g := range s.grants {
		if g.binding.Seat == seat && g.binding.Role == Delegate {
			return true
		}
	}
	return false
}

func (s *Service) retireDelegates(actor *Grant, activity wire.Request) {
	var press *keyPress
	if activity.Op == "activity" && activity.Input == "key" {
		press = &keyPress{id: activity.CommandID}
	}
	for g := range s.grants {
		if g.binding.Seat == activity.Seat && g.binding.Role == Delegate {
			if g.AdviceOnly() && activity.Op == "activity" {
				if g.owner == actor {
					g.advice.key.Store(press)
				} else {
					g.advice.key.Store(nil)
				}
			} else {
				s.RevokeLocked(g)
			}
		}
	}
}

func (s *Service) live(g *Grant) bool {
	if _, found := s.grants[g]; !found {
		return false
	}
	if !s.now().Before(g.expires) {
		s.RevokeLocked(g)
		return false
	}
	return true
}

// ViewedLocked marks only this connection, after a successful fresh view.
func (s *Service) ViewedLocked(g *Grant) {
	if s.live(g) {
		s.grants[g] = true
	}
}

// AuthorizeLocked runs before any dedupe or seat-dependent lookup. The
// host has already used DecodeRequest and must choose the projection by
// role, never by a request field.
func (s *Service) AuthorizeLocked(g *Grant, r wire.Request) string {
	if !s.live(g) || !g.binding.allows(r) {
		return denied
	}
	if g.AdviceOnly() && !AdviceAllows(g.binding.Match, g.binding.Seat, r) {
		return denied
	}
	if r.Cmd == "table" && (r.Op == "send" || r.Op == "inbox") && !s.state.Rooms[r.Channel].member(r.Seat) {
		return denied
	}
	if s.frozen {
		return fault
	}
	return ""
}

func (b Binding) allows(r wire.Request) bool {
	if r.Cmd == "rule" || r.Cmd == "doctor" {
		return r.Match == "" && r.Seat == ""
	}
	if r.Match != b.Match || r.Seat != b.Seat {
		return false
	}
	player := b.Role == Principal || b.Role == Delegate
	switch r.Cmd {
	case "view", "wait", "log", "why":
		return true
	case "new":
		return b.Role == Principal && b.Create
	case "table":
		switch r.Op {
		case "status", "inbox":
			return player
		case "configure", "activity", "revoke":
			return b.Role == Principal
		case "send":
			return b.Role == Principal || b.Role == Delegate && b.TrustedSend
		}
	case "expand", "preview", "commit", "draft", "undo":
		repair := strings.HasPrefix(r.Basis, "ctl.amend@")
		if r.Cmd == "expand" {
			return repair && b.Role == Referee || !repair && player
		}
		if repair || r.Action != nil && r.Action.Kind == "amend" {
			return repair && b.Role == Referee && (r.Cmd == "preview" || r.Cmd == "commit") &&
				r.Action != nil && r.Action.Kind == "amend"
		}
		return player
	}
	return false
}

// Decision contains only checked public phase, prompt metadata, the
// projected preview prefix and trusted confirmation for the exact repair.
type Decision struct {
	Phase     wire.ID
	Tags      []wire.Tag
	Preview   *wire.PreviewData
	Confirmed bool
}

// AdmitLocked rechecks authority immediately before a fresh game write.
// A delegate cannot convey confirmation or promote itself to principal.
func (s *Service) AdmitLocked(g *Grant, r wire.Request, d Decision) string {
	if code := s.AuthorizeLocked(g, r); code != "" {
		return code
	}
	if !r.IsWrite() || r.Cmd == "table" {
		return denied
	}
	r, code := checked(r)
	if code != "" {
		return code
	}
	if g.binding.Role == Delegate {
		p := s.state.Seats[r.Seat].Policy
		if !p.Enabled {
			return denied
		}
		if s.remaining(r.Seat, s.now()) > 0 {
			return "LEASE_HELD"
		}
		if !s.grants[g] {
			return confirm
		}
		if code := checkDecision(p, r, d); code != "" {
			return code
		}
	}
	if g.binding.Role == Referee && (d.Preview == nil || !d.Confirmed) {
		return confirm
	}
	// Validation and order evaluation may cross the expiry instant even
	// though the lock excludes all other changes of authority.
	return s.AuthorizeLocked(g, r)
}

// Also guard direct Go callers and detach mutable fields before retaining
// anything in the private snapshot.
func checked(r wire.Request) (wire.Request, string) {
	p, err := wire.Canonical(r)
	if err != nil {
		return wire.Request{}, "USAGE"
	}
	req, err := wire.DecodeRequest(p)
	return req, wire.ErrorCode(err)
}
