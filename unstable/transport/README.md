# Local stream API

Import `bge.invalid/engine/unstable/transport` and `bge.invalid/engine/wire`.

```go
// B, after local validation
reply := transport.RoundTrip(ctx, req) // wire.Request -> wire.Response
// Use reply.ExitCode() even on binding, framing or transport failure.

// Trusted relay, one listener per fixed grant
ln, err := transport.Listen(endpoint) // (net.Listener, error)
// check err, publish ln.Addr().String() as BGE_ENDPOINT
err = transport.Serve(ctx, ln, func(ctx context.Context, req wire.Request) wire.Response {
    // Check fixed binding and relay restrictions, then call the bound upstream.
    return upstream(ctx, req)
})
```

* `ResolveEndpoint() (string, error)` uses BGE_ENDPOINT and/or a single address
  in .bge-seat in the current directory. Both must agree. RoundTrip resolves
  it, calls once and closes. No retries or implicit principal.
* `Listen(endpoint string) (net.Listener, error)` accepts an absolute Unix
  socket path or a Windows local named pipe (`\\.\pipe\bge-<name>`).
  Use an existing owner-only directory (0700) on Unix. Windows names allow
  ASCII letters, digits, periods, underscores and hyphens. Empty chooses a
  fresh private address. No TCP. Serve owns and closes ln.
* `type Handler func(context.Context, wire.Request) wire.Response`.
  `Serve(context.Context, net.Listener, Handler) error` runs until cancellation.
  `ServeConn(context.Context, net.Conn, Handler) error` serves a single
  already-bound connection. Both close their connections on return.
* `Dial(ctx context.Context, endpoint string) (*Client, error)` or
  `NewClient(conn net.Conn) *Client` for an already-bound stream.
  `(*Client).Call(context.Context, wire.Request) wire.Response` serializes
  calls. `(*Client).Close() error` retires the stream. Do not reconnect a
  revoked upstream.
* `Matches(wire.Request, wire.Response) bool` checks the command, operation,
  receipt or table acknowledgment of a decoded reply. An incomplete or
  inconsistent response retires the stream. A write then returns
  OUTCOME_UNKNOWN. The client allows 90 seconds and 64 MiB per reply.

One canon-v1 JSON request and response per LF, one exchange at a time.
Never send a grant, principal selector, store directory or process arguments
on this stream. The listener or connection is bound by the trusted operator.
