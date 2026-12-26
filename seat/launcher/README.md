# Bound seat launcher

For an embedded host, use [host.Operator.Bind](../../host/host.go) to issue
the grant and start its relay together. Pass a `*launcher.Harness` to start
a delegate process or nil to manage the shell yourself. Give the shell
only the address from `relay.Endpoint()`. Call `relay.Close()` to retire it.

The lower-level `bge.invalid/engine/seat/launcher` package reserves a fresh
local address with `transport.Listen` and runs `transport.Serve`. There is
no address reuse, discovery, grant selection, server startup or reconnect.

Use `launcher.PilotHandler()` for the pilot entry point. It pins the resolved
address and accepts only the launcher’s delegate namespace. Return exit 4 on
binding failure. Never infer caller identity from table status. This check
prevents accidental principal selection in supported shells. The host always
checks the grant. A name is no defense against a hostile same-user process.

## Engine-internal host handoff

Provision one grant under the match lock and use its **same** binding and
lifetime for the host handler and launcher. Leave `TrustedSend` false. For a
grant `g` from [table](../../unstable/table/README.md) and a fixed
`upstream transport.Handler` from [host](../../unstable/host/README.md), after
releasing the lock, the delegate launch looks like this.

```go
b := launcher.ForGrant(g)
s, err := launcher.Launch(ctx, b, upstream, launcher.Harness{
    Executable: absoluteHarnessPath, BGE: absoluteBGEPath,
    WorkdirOnly: false,
})
if err != nil {
    return err
}
defer s.Close()
return s.Wait()
```

For a relay alone use `launcher.StartRelay(ctx, b, upstream)` and supply
`s.Endpoint()` to the intended client. Both functions return
`(*launcher.Session, error)`. A nil handler, missing lifetime, invalid role,
invalid ID or retired grant fails closed. The handler must support concurrent
streams, honor context cancellation, reauthorize under the match lock on
every request and wait wakeup, and return only the authorized projection.
It owns policy, leases, retries, audience checks and repair confirmation.
The launcher takes no grant object or credential. The operator owns grant
revocation and any upstream connection's final close.

| Role | Relay access beyond projected view, log, wait, why, rule and doctor |
| --- | --- |
| Principal | Player actions, status, inbox, activity, configure, revoke and creation with `Create` |
| Delegate | Player actions under host policy, status and inbox |
| Referee | Expand, preview and commit for amend controls only |
| Observer | None |

For a grant from server.Advise, use ForGrant and keep the relay inside
the trusted client. Only view, ordinary expand and preview, projected why
and public rule may cross it. Give the model only typed read operations.

Player actions include expand, preview, commit, draft and undo. Every shell
relay rejects raw table `send`. Use separate trusted drivers for speech.
Only rule and doctor omit match and seat. A wrong binding or role returns
`NOT_YOURS` (exit 4) without calling the host.

## Harness and lifetime

`Launch` accepts delegates only. Provide trusted absolute paths to a
foreground executable and `bge` (`bge.exe` on Windows) in a trusted bin
directory. The executable takes no arguments and must not detach or leave
descendants running. Standard streams are discarded. The launcher passes
only the bin directory on PATH, public `BGE_MATCH` and `BGE_SEAT`, private
home and temp paths, and one relay address. Windows also gets private
profile and application data paths and Go's required SystemRoot.

By default the address goes in `BGE_ENDPOINT`. With `WorkdirOnly` the child
gets a single-line `.bge-seat` in its fresh directory instead. The CLI uses
[transport resolution](../../unstable/transport/README.md) in the current
directory only. Each directory is created under the operator's local temp
root with Unix mode 0700 or a protected, inheritable Windows user DACL.

Closing the grant channel, reaching expiry, canceling the context or calling
`s.Close()` retires the relay and stops the direct child. Child exit also
retires the relay. Wait for `s.Done()` or call `s.Wait()` for the cleanup
result before switching seats. Close also waits, so never call it from an
upstream handler or while holding the match lock. Startup and runtime errors
are fixed sentinels. `ErrCleanup` means workdir removal failed. A lost write
reply can mean `OUTCOME_UNKNOWN`. The launcher never retries it. Reauthorize
and start fresh after restart or a seat change.

This implements the cooperative local guarantee of DESIGN §10.1. It does
not isolate hostile same-user processes, manage detached children, erase
server drafts or manage external driver caches, subscriptions or audio.
Use the same grant lifetime to retire those driver resources.

## Verification

Run from the engine module.

```sh
go test -count=1 ./seat/launcher/...
go vet ./seat/launcher/...
```

The tests use real local streams, a mock host and a copy of the Go test
executable as a benign child. No agent, game, store or account is needed.
