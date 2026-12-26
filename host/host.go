// Package host embeds the local authority in a trusted program. Use Serve
// for an unprovisioned catalog listener or Open for an operator that can
// grant access to matches. Give a seat shell only its relay endpoint.
package host

import (
	"context"
	"sync"
	"time"

	"bge.invalid/engine/plugin"
	"bge.invalid/engine/seat"
	"bge.invalid/engine/seat/launcher"
	"bge.invalid/engine/seat/operator"
	authority "bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/wire"
)

// Config describes one authority. Dir is its private store directory.
// Use plugin.Compose(games...) to select the available games and books.
type Config struct {
	Games plugin.Catalog
	Dir   string
	// Endpoint is required for Serve and must be empty for Open.
	Endpoint string
	// CatalogRoot optionally selects an absolute trusted offline book root.
	// Game loaders still use the installed binary's root.
	CatalogRoot string
}

func (c Config) resolve() (authority.Config, error) {
	cfg, err := authority.GameConfig(plugin.Entries(c.Games)...)
	cfg.Dir, cfg.Endpoint, cfg.CatalogRoot = c.Dir, c.Endpoint, c.CatalogRoot
	return cfg, err
}

// Serve holds the store lock and serves only doctor and rule until ctx ends.
// Endpoint must be a local named pipe or an owner-only Unix socket address.
// No request on it can choose a role, provision a grant or inspect a match.
func Serve(ctx context.Context, c Config) error {
	cfg, err := c.resolve()
	if err != nil {
		return err
	}
	return authority.Serve(ctx, cfg)
}

// Operator owns the store and the right to grant and revoke access. Keep it
// outside seat programs. Always Close it, even after canceling a context.
type Operator struct{ state *owner }

type owner struct {
	server  *authority.Server
	mu      sync.Mutex
	closing bool
	relays  sync.WaitGroup
}

// Open acquires exclusive ownership. The context bounds lock acquisition.
// No listener is started until the operator explicitly calls Bind.
func Open(ctx context.Context, c Config) (*Operator, error) {
	if c.Endpoint != "" {
		return nil, transport.ErrBinding
	}
	cfg, err := c.resolve()
	if err != nil {
		return nil, err
	}
	s, err := authority.OpenConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Operator{state: &owner{server: s}}, nil
}

// Role determines the actions a grant may request. Host policy and the
// availability of an appropriate projection still apply.
type Role string

const (
	Principal Role = Role(table.Principal)
	Delegate  Role = Role(table.Delegate)
	Observer  Role = Role(table.Observer)
	Referee   Role = Role(table.Referee)
)

// Binding fixes the match, seat and role for a grant's entire lifetime.
// Set Create only on a principal that needs to issue a wire "new" command.
type Binding struct {
	Match, Seat string
	Role        Role
	Create      bool
}

func (b Binding) binding() table.Binding {
	return table.Binding{Match: b.Match, Seat: b.Seat, Role: table.Role(b.Role), Create: b.Create}
}

// Grant authorizes in-process wire calls on exactly one binding. Use Bind
// instead to provision a separate shell. Never pass the operator to a seat.
type Grant struct {
	grant *table.Grant
	call  seat.Handler
}

// Grant provisions a time-limited capability. The second result is a wire
// rejection code, empty on success. Revoke temporary creator grants promptly.
func (o *Operator) Grant(b Binding, ttl time.Duration) (*Grant, string) {
	s := o.state.server
	g, code := s.Grant(b.binding(), ttl)
	if code != "" {
		return nil, code
	}
	return &Grant{grant: g, call: s.Handler(g)}, ""
}

// Do submits one wire request through the host's normal authorization and
// projection, including seat-local event lookup for "why".
func (g *Grant) Do(ctx context.Context, req wire.Request) wire.Response {
	if g == nil || g.call == nil {
		return wire.Failure("NOT_YOURS")
	}
	return g.call(ctx, req)
}

// Done closes on retirement. Check Expires too, as idle grants expire lazily.
func (g *Grant) Done() <-chan struct{} { return g.grant.Done() }

// Expires returns the absolute deadline for this grant.
func (g *Grant) Expires() time.Time { return g.grant.Expires() }

// Revoke retires a grant issued by this operator and wakes any waiting calls.
func (o *Operator) Revoke(g *Grant) {
	if g != nil {
		o.state.server.Revoke(g.grant)
	}
}

// Relay owns a fresh local seat endpoint and its revocable grant.
type Relay struct{ seat *operator.Seat }

// Bind provisions a shell until cancellation, expiry or Close. Pass nil for
// a separately managed shell. Only a delegate may use a launcher harness.
// The second result is a wire rejection code, empty on success.
func (o *Operator) Bind(ctx context.Context, b Binding, ttl time.Duration, h *launcher.Harness) (*Relay, string) {
	s := o.state
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return nil, "NOT_YOURS"
	}
	s.relays.Add(1)
	s.mu.Unlock()
	live, code := operator.Bind(ctx, s.server, b.binding(), ttl, h)
	if code != "" {
		s.relays.Done()
		return nil, code
	}
	go func() { <-live.Done(); s.relays.Done() }()
	return &Relay{seat: live}, ""
}

// Endpoint supplies the BGE_ENDPOINT or .bge-seat value for this shell.
func (r *Relay) Endpoint() string { return r.seat.Endpoint() }

// Done closes after the relay drains and its grant is revoked.
func (r *Relay) Done() <-chan struct{} { return r.seat.Done() }

// Close stops the relay and waits for retirement.
func (r *Relay) Close() error { return r.seat.Close() }

// Close stops admission, drains active calls, revokes grants, releases the
// store and waits for relay retirement. It is safe to call more than once.
func (o *Operator) Close() error {
	s := o.state
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	err := s.server.Close()
	s.relays.Wait()
	return err
}
