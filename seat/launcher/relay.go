// Package launcher binds one local relay and optionally one fresh harness to
// a grant already authorized by the host. It never acquires a credential.
package launcher

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/kernel/wire"
)

type Role string

const (
	Principal Role = "principal"
	Delegate  Role = "delegate"
	Referee   Role = "referee"
	Observer  Role = "observer"
)

// Binding describes the grant behind the handler. Revoked and Expires are
// required and come from that grant's Done() and Expires().
type Binding struct {
	Match, Seat wire.ID
	Role        Role
	Create      bool
	AdviceOnly  bool
	Revoked     <-chan struct{}
	Expires     time.Time
}

// ForGrant copies the restriction and lifetime without exposing a grant to a child.
func ForGrant(g *table.Grant) Binding {
	if g == nil {
		return Binding{}
	}
	b := g.Binding()
	return Binding{Match: b.Match, Seat: b.Seat, Role: Role(b.Role), Create: b.Create,
		AdviceOnly: g.AdviceOnly(), Revoked: g.Done(), Expires: g.Expires()}
}

func (b Binding) retired() bool {
	select {
	case <-b.Revoked:
		return true
	default:
		return !time.Now().Before(b.Expires)
	}
}

func (b Binding) valid() bool {
	if !wire.ValidID(b.Match) || !wire.ValidID(b.Seat) || b.Revoked == nil || b.retired() {
		return false
	}
	if b.AdviceOnly && b.Role != Delegate {
		return false
	}
	switch b.Role {
	case Principal:
		return true
	case Delegate, Referee, Observer:
		return !b.Create
	}
	return false
}

// The transport has already checked the closed request variant and path.
// The host must still recheck the grant under the match lock.
func (b Binding) allows(r wire.Request) bool {
	if b.AdviceOnly {
		return b.Role == Delegate && table.AdviceAllows(b.Match, b.Seat, r)
	}
	if r.Cmd == "rule" || r.Cmd == "doctor" {
		return r.Match == "" && r.Seat == ""
	}
	if r.Match != b.Match || r.Seat != b.Seat {
		return false
	}
	player := b.Role == Principal || b.Role == Delegate
	switch r.Cmd {
	case "view", "log", "wait", "why":
		return true
	case "new":
		return b.Role == Principal && b.Create
	case "table":
		switch r.Op {
		case "status", "inbox":
			return player
		case "activity", "configure", "revoke":
			return b.Role == Principal
		}
		// Raw send is never exposed by a shell relay.
	case "expand", "preview", "commit", "draft", "undo":
		repair := strings.HasPrefix(r.Basis, "ctl.amend@")
		amend := r.Action != nil && r.Action.Kind == "amend" ||
			len(r.Path) > 0 && r.Path[0].IDs[0] == "amend"
		if r.Cmd == "expand" && len(r.Path) == 0 {
			amend = repair
		}
		if repair || amend {
			return b.Role == Referee && repair && amend
		}
		return player
	}
	return false
}

var (
	ErrBinding = errors.New("invalid launcher binding")
	ErrRelay   = errors.New("local relay unavailable")
	ErrHarness = errors.New("harness unavailable")
	ErrCleanup = errors.New("harness cleanup failed")
)

// Session owns the listener and any launched process. Its address never changes.
type Session struct {
	endpoint string
	cancel   context.CancelFunc
	done     chan struct{}
	err      error
}

func (s *Session) Endpoint() string { return s.endpoint }

// Done closes after the relay drains and any child and workdir are retired.
func (s *Session) Done() <-chan struct{} { return s.done }

func (s *Session) Wait() error {
	<-s.done
	return s.err
}

// Close is idempotent. Cancel the grant context instead when inside a handler.
func (s *Session) Close() error {
	s.cancel()
	return s.Wait()
}

// StartRelay listens on a fresh local address until revocation, expiry or
// cancellation. The fixed upstream must honor cancellation and be safe for
// simultaneous callers on different local streams.
func StartRelay(ctx context.Context, b Binding, upstream transport.Handler) (*Session, error) {
	return start(ctx, b, upstream, nil)
}

func start(parent context.Context, b Binding, upstream transport.Handler, cfg *Harness) (*Session, error) {
	if !b.valid() || upstream == nil || parent.Err() != nil {
		return nil, ErrBinding
	}
	ln, err := listenFor(b.Role)
	if err != nil {
		return nil, ErrRelay
	}
	ctx, cancel := context.WithDeadline(parent, b.Expires)
	go func() {
		select {
		case <-b.Revoked:
			cancel()
		case <-ctx.Done():
		}
	}()
	s := &Session{endpoint: ln.Addr().String(), cancel: cancel, done: make(chan struct{})}
	var child *exec.Cmd
	if cfg != nil {
		child, err = cfg.launch(ctx, b, s.endpoint)
		if err != nil {
			cancel()
			ln.Close()
			return nil, err
		}
	}

	served := make(chan error, 1)
	go func() {
		err := transport.Serve(ctx, ln, func(call context.Context, r wire.Request) wire.Response {
			if call.Err() != nil || b.retired() || !b.allows(r) {
				return wire.Failure("NOT_YOURS")
			}
			reply := upstream(call, r)
			if call.Err() != nil || b.retired() {
				if r.IsWrite() {
					return wire.Failure("OUTCOME_UNKNOWN")
				}
				return wire.Failure("NOT_YOURS")
			}
			return reply
		})
		// Cancellation can wake Accept before the transport's asynchronous
		// Close finishes removing its socket directory. Join that cleanup
		// through the local listener's idempotent Close before signaling Done.
		_ = ln.Close()
		cancel()
		served <- err
	}()
	go func() {
		defer close(s.done)
		if child != nil {
			if child.Wait() != nil && ctx.Err() == nil {
				s.err = ErrHarness
			}
			cancel()
		}
		if <-served != nil {
			s.err = ErrRelay
		}
		if child != nil && os.RemoveAll(child.Dir) != nil {
			s.err = ErrCleanup
		}
	}()
	return s, nil
}
