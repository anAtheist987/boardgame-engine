# Disposable test seat

Import `bge.invalid/engine/unstable/host/testrelay` with `-tags bge_test` for a disposable seat. All Go files here require the tag.

## Rerun from the engine module root

```powershell
go build -tags bge_test ./unstable/host/testrelay/...
go vet -tags bge_test ./unstable/host/testrelay/...
go run -tags bge_test ./unstable/host/testrelay/smoke

# Repeat with the ordinary CLI (no build tags on bge).
go build -o bin/bge.exe ./cmd/bge
go run -tags bge_test ./unstable/host/testrelay/smoke -bge ./bin/bge.exe

# Expect no compiled files in either package and no relay dependency.
go list -e -f '{{.ImportPath}} {{.GoFiles}} {{.IgnoredGoFiles}}' ./unstable/host/testrelay ./unstable/host/testrelay/smoke
$deps = go list -deps ./cmd/bge
if ($LASTEXITCODE -or ($deps -match '^bge.invalid/engine/unstable/host/testrelay')) { throw 'production check failed' }
```

Both smoke modes use a fresh local pipe or socket. The second repeats the
requests through a fresh process per call using `<cmd> --json-stdin`, an
empty working directory and only the endpoint as its seat binding. It checks
the exit, one LF-terminated response, empty stderr and upstream call counts.
The smoke cancels a parked wait and checks both the existing connection and
a new dial to the retired address. A second, delegate-only binding rejects
creation, closes on the grant signal and cannot be started again with that
retired grant. Any failed check exits nonzero.

For manual probes, leave this running in a private terminal until Ctrl+C
or the one-hour fixture deadline.

```powershell
go run -tags bge_test ./unstable/host/testrelay/smoke serve
```

In a fresh PowerShell session without a local `.bge-seat`, set the endpoint
to the single address printed by the fixture. Do not share the address.

```powershell
$env:BGE_ENDPOINT = Read-Host 'Fixture address'
try {
    ./bin/bge.exe doctor               # 0, version testrelay
    ./bin/bge.exe view -m m1 -s A      # 2, UNSUPPORTED
    ./bin/bge.exe view -m m1 -s B      # 4, NOT_YOURS
    ./bin/bge.exe view -m m2 -s A      # 4, NOT_YOURS
} finally {
    Remove-Item Env:BGE_ENDPOINT
}
```

The injected double has no store or games. A same-seat `new` or `view`
reaches it and returns `UNSUPPORTED` at rev 0. Only plain `doctor` succeeds.
This smoke supplies transport evidence only. It cannot serve as a J live
subject or demonstrate DEMO progress.

## H and checkdriver integration

For a disposable creator probe the operator supplies one grant lifetime
and one already-bound `transport.Handler` such as `s.Bind(binding)`. A fixed
`*transport.Client` also works via its `Call` method. Keep ownership of the
upstream in H. `Start` caps the fixture lifetime at one hour so an abandoned
fixture expires. Its creator filter permits `new` and limits table operations
to `status` and `inbox`. Creation still requires upstream permission.

```go
r, err := testrelay.Start(grantCtx, match, seat, boundHandler)
if err != nil {
    return err
}
defer r.Close()
// Use an absolute bge path and a fresh, empty seat directory.
cmd := exec.CommandContext(grantCtx, bgePath, "view", "-m", match, "-s", seat)
cmd.Dir = seatDir
cmd.Env = []string{"BGE_ENDPOINT=" + r.Endpoint()}
// Run the child and check the wire reply and exit.
```

For a provisioned grant `g`, checkdriver passes the real role, retirement signal and
deadline directly from A. Use the same grant for H's fixed handler.

```go
b := g.Binding()
r, err := testrelay.StartBound(ctx, launcher.Binding{
    Match: b.Match, Seat: b.Seat, Role: launcher.Role(b.Role),
    Create: b.Create, Revoked: g.Done(), Expires: g.Expires(),
}, s.Handler(g))
```

Check the error before publishing the address. Keep `TrustedSend` disabled.
Use `s.Revoke(g)` on retirement. A closes the relay on revocation or expiry.
For the injected form cancel the grant context on the same events.
Cancel on seat switch or shutdown before dropping the host.
`<-r.Done()` waits for listener and client shutdown. `r.Close() error`
also cancels, waits and returns the serve result. Call it outside the handler.
Close the upstream in its owner and discard the binding. Start fresh only
after reauthorization. No upstream lookup, replacement or reconnect occurs.

The relay checks exact match and seat before forwarding. Only `rule` and
`doctor` omit both fields in wire v1. `StartBound` preserves the
[launcher role policy](../../../seat/launcher/README.md). Principals
can submit `activity`, `configure` and `revoke` for takeover. Delegates can
only read `status` and `inbox` on the table stream. All shell roles deny
raw `send`. The upstream must independently
authorize each operation under its lock, handle cancellation and return
only safe projected responses. J controls stay in checkdriver, outside
this stream. The local endpoint grants its holder access to this seat
within those limits. Same-user shells are outside the isolation guarantee.
