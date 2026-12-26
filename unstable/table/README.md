# Table admission API for H

Import `bge.invalid/engine/unstable/table` and `bge.invalid/engine/wire` (DTO contract 729c2f8).
One Service per match. H holds **the same exclusive match lock** across
each sequence below, including the final game append. All methods ending
in Locked require that lock. Release it before parking a wait, calling a
network peer or requesting human input. No transport or kernel callbacks.

```go
// Once under the store lock. Clock defaults to time.Now.
t, err := table.Open(table.Config{
    Match: match, Now: time.Now, Store: store, Catalog: catalog,
    Uncertain: false, // true if recovery cannot establish a fresh start
})

// Trusted operator only, under the match lock. TTL must be positive.
g, code := t.GrantLocked(table.Binding{
    Match: match, Seat: seat, Role: table.Principal, Create: true,
}, time.Hour)
// code == "" on success. Otherwise return wire.Failure(code).
// Bind *table.Grant to one upstream. Roles are table.Principal,
// table.Delegate, table.Observer and table.Referee (type table.Role).
// Delegate sends require Binding.TrustedSend=true only on a trusted
// driver connection. Leave false on every harness relay.
b := g.Binding() // immutable copy. Use b.Role to choose projection.
done := g.Done() // <-chan struct{}, closed on retirement
expires := g.Expires() // time.Time, also cap parked waits at expiry
t.RevokeLocked(g) // operator shutdown or seat switch
```

H decodes the packet with `wire.DecodeRequest` and performs these steps
under the match lock.

1. `code := t.AuthorizeLocked(g, req)` on **every** call and wait wake.
   Match and seat are assertions. Use the fixed binding for projection.
   Route doctor/rule to the bound edition. Observer gets only public
   reads, referee gets public reads and amend controls. Check the projection
   audience on game retries too. Never return a private cached result
   to a public role. Do game dedupe, then name/basis checks.
2. For table requests return `t.HandleLocked(g, req, base)` directly.
   `base` is a wire.Response supplying only authorized Rev, Now, Next
   and Links. A zero base is fine without a position. HandleLocked also
   checks authorization itself. No game log, receipt or wake for table ops.
3. On a successful fresh game view call `t.ViewedLocked(g)` before
   unlocking. New delegates need this before writing. For a new game
   write (including creation) call
   `code := t.AdmitLocked(g, req, table.Decision{Phase: phase, Tags: tags, Preview: preview, Confirmed: confirmed})`
   immediately before durability under that same lock. Phase is a public
   ID, Tags are the current prompt's `[]wire.Tag`, Preview is the checked
   `*wire.PreviewData` for that request, Confirmed is a trusted referee
   confirmation for amend. Never derive any of these from client flags.
   An empty code allows the write. Never call admission on game recovery.

`table.Store` is a private per-match interface with
`Load() ([]byte, error)` (empty on first use) and `SaveSync([]byte) error`
(atomically install a complete snapshot and sync before returning success).
H owns files and OS locking. Supply a non-nil store. On uncertain write
the service freezes until reopened. No grants survive reopening. Recovery
protects a fresh 15 s lease for seats with activity, or everyone if Uncertain.

`table.Catalog` is `map[table.Field]string` keyed by
`table.Field{Kind: actionKind, Source: "slot", Field: slotName}` or a
visible event kind as Source. Values are "string", "bool", "int" or
"ids" (subset slot). Nil denies all order definitions. The trusted host
updates rooms using `code := t.ChannelsLocked(channels)` with the complete
current `[]wire.Channel` for the match. Remaining is computed by the service.
Call on public window or membership change before serving further requests.

## Admission and recovery choices

- Every new delegate connection needs a fresh game view before a new write.
  Expiry is checked on access. Use both Done and Expires for parked waits.
- L1 reserves strategic prompts and undo, since undo could reverse a
  strategic choice. Missing prompt tags, missing order inputs, no matching
  event or a possible later match across a stop require confirmation.
  A visible violation blocks even if another predicate is unknown.
- Quotas share a counter by seat, channel kind and public window, so
  changing rooms or grants cannot buy extra sends. Use distinct window
  IDs for distinct allowances. A membership change starts an empty room
  generation and invalidates old delivery receipts, even under the same
  public ID. To retire pending packets addressed to a previous audience,
  H should supply a fresh public channel ID when it changes the audience.
- One checksummed snapshot contains policies, room messages, quotas and
  exact table acknowledgments. Its rewrite cost grows with table history.
  Open verifies it and never calls game replay. The host must supply the
  same order catalog at recovery.

## Local checks

Use the wire implementation of the pinned DTOs. The initial commit only
contained fail-closed codec stubs. Run with `GOMAXPROCS=4`.

```sh
go test -count=1 ./internal/table
go test -count=1 -cover ./internal/table
go vet ./internal/table
go test -race -count=3 ./internal/table
```

The race detector needs a supported Go and C toolchain. The regular suite
also forces both orders of takeover and delivery under a shared mutex,
and injects storage failures before and after durable replacement.
