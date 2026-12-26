// Package operator binds trusted host grants to local relays without exporting
// an upstream credential or a mechanism for clients to choose a different seat.
package operator

import (
	"context"
	"errors"
	"time"

	"bge.invalid/engine/seat/launcher"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
)

type Host interface {
	Grant(table.Binding, time.Duration) (*table.Grant, string)
	Handler(*table.Grant) transport.Handler
	Revoke(*table.Grant)
}

// Seat owns exactly one relay. Replacing a seat requires closing it and
// provisioning another one. A new seat never inherits this seat's work.
type Seat struct {
	relay *launcher.Session
	done  chan struct{}
}

func (s *Seat) Endpoint() string      { return s.relay.Endpoint() }
func (s *Seat) Done() <-chan struct{} { return s.done }
func (s *Seat) Close() error {
	err := s.relay.Close()
	<-s.done
	return err
}

// Bind is called only by the trusted match owner. A principal is never a
// harness. A nil harness creates a local relay for a separately managed client.
// The returned code is a public wire failure code, empty on success.
func Bind(ctx context.Context, host Host, req table.Binding, ttl time.Duration, harness *launcher.Harness) (*Seat, string) {
	if host == nil || ctx.Err() != nil || req.TrustedSend || (harness != nil && req.Role != table.Delegate) {
		return nil, "NOT_YOURS"
	}
	g, code := host.Grant(req, ttl)
	if code != "" {
		return nil, code
	}
	if g == nil {
		return nil, "INTERNAL"
	}
	b := g.Binding()
	if b != req {
		host.Revoke(g)
		return nil, "NOT_YOURS"
	}
	binding := launcher.Binding{Match: b.Match, Seat: b.Seat, Role: launcher.Role(b.Role), Create: b.Create,
		Revoked: g.Done(), Expires: g.Expires()}
	var relay *launcher.Session
	var err error
	if harness == nil {
		relay, err = launcher.StartRelay(ctx, binding, host.Handler(g))
	} else {
		relay, err = launcher.Launch(ctx, binding, host.Handler(g), *harness)
	}
	if err != nil {
		host.Revoke(g)
		if errors.Is(err, launcher.ErrBinding) {
			return nil, "NOT_YOURS"
		}
		return nil, "INTERNAL"
	}
	s := &Seat{relay: relay, done: make(chan struct{})}
	go func() {
		<-relay.Done()
		host.Revoke(g)
		close(s.done)
	}()
	return s, ""
}
