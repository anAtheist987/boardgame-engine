//go:build bge_test

// Package testrelay gives an external test client one disposable local seat.
// The operator supplies the authority and its lifetime out of band.
package testrelay

import (
	"context"
	"time"

	"bge.invalid/engine/seat/launcher"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/kernel/wire"
)

// Relay owns the downstream listener and connections, never the host or store.
type Relay = launcher.Session

// Start exposes one disposable test creator's game commands and read-only
// table access. Cancel grant on revocation or host shutdown. For an actual
// grant with its own expiration and retirement signal use StartBound.
func Start(grant context.Context, match, seat string, upstream transport.Handler) (*Relay, error) {
	if upstream == nil {
		return nil, transport.ErrBinding
	}
	// Only the disposable creator fixture restricts table access to reads.
	ctx, cancel := context.WithTimeout(grant, time.Hour)
	expires, _ := ctx.Deadline()
	r, err := StartBound(ctx, launcher.Binding{
		Match: match, Seat: seat, Role: launcher.Principal, Create: true,
		Revoked: ctx.Done(), Expires: expires,
	}, func(ctx context.Context, req wire.Request) wire.Response {
		if req.Cmd == "table" && req.IsWrite() {
			return wire.Failure("NOT_YOURS")
		}
		return upstream(ctx, req)
	})
	if err != nil {
		cancel()
		return nil, err
	}
	go func() {
		<-r.Done()
		cancel()
	}()
	return r, nil
}

// StartBound leaves role checks to launcher. The fixed upstream must
// honor cancellation and reauthorize under its lock.
func StartBound(parent context.Context, binding launcher.Binding, upstream transport.Handler) (*Relay, error) {
	if upstream == nil {
		return nil, transport.ErrBinding
	}
	// Multiple CLI invocations share one upstream exchange slot.
	busy := make(chan struct{}, 1)
	return launcher.StartRelay(parent, binding, func(ctx context.Context, req wire.Request) wire.Response {
		select {
		case busy <- struct{}{}:
			defer func() { <-busy }()
		case <-ctx.Done():
			return wire.Failure("NOT_YOURS")
		}
		select {
		case <-binding.Revoked:
			return wire.Failure("NOT_YOURS")
		default:
		}
		if ctx.Err() != nil || !time.Now().Before(binding.Expires) {
			return wire.Failure("NOT_YOURS")
		}
		return upstream(ctx, req)
	})
}
