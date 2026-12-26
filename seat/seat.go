// Package seat sends wire v1 requests to the local relay assigned to this
// shell. The operator supplies BGE_ENDPOINT or a .bge-seat file in the
// current directory. If both exist they must agree. No parent search,
// principal fallback, or per-request credential selection is available.
package seat

import (
	"context"

	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/wire"
)

// Handler is a call on an already bound seat, for example Conn.Do.
type Handler = func(context.Context, wire.Request) wire.Response

// ResolveEndpoint validates the binding without dialing it. The address
// identifies a relay. Only that relay and the host can authorize a request.
func ResolveEndpoint() (string, error) { return transport.ResolveEndpoint() }

// Matches checks that a decoded response corresponds to the request,
// including its receipt or table acknowledgement when applicable.
func Matches(req wire.Request, resp wire.Response) bool { return transport.Matches(req, resp) }

// RoundTrip resolves the binding, connects, sends one request and closes.
// Missing or conflicting bindings return NOT_YOURS. Use Dial for a session.
func RoundTrip(ctx context.Context, req wire.Request) wire.Response {
	return transport.RoundTrip(ctx, req)
}

// Conn owns one local stream. Obtain it with Dial and close it when done.
// Changing the environment or working directory never redirects a Conn.
type Conn struct{ client *transport.Client }

// Dial resolves the current shell's binding once and opens its stream.
// The context controls connection setup only.
func Dial(ctx context.Context) (*Conn, error) {
	addr, err := ResolveEndpoint()
	if err != nil {
		return nil, err
	}
	c, err := transport.Dial(ctx, addr)
	if err != nil {
		return nil, err
	}
	return &Conn{client: c}, nil
}

// Do serializes callers, allowing one outstanding request. A lost or
// inconsistent reply retires the stream. A write then returns OUTCOME_UNKNOWN.
// Neither Do nor RoundTrip retries. Keep the original packet and command ID
// until the outcome is resolved on the same authorized binding.
func (c *Conn) Do(ctx context.Context, req wire.Request) wire.Response {
	return c.client.Call(ctx, req)
}

// Close interrupts any outstanding exchange and releases the stream.
func (c *Conn) Close() error { return c.client.Close() }
