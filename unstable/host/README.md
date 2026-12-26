# Authority internals

For a new embedding, start with [host.Open and Operator.Grant](../../host/host.go)
and [the tested DEMO transcript](../../examples/demo/engine_test.go).
Use [plugin.Compose](../../plugin/catalog.go) to select games. Each registration
has an exact ID, an optional loader and a list of admitted books. Duplicate
IDs fail before serving. Book lookup and permission to create a match are
separate decisions.

The following notes describe the implementation behind the public host.
Its Server, table bindings and test hooks are private to the authority.

## Serve API
```go
// bge serve --store DIR --endpoint ADDR
err := host.Serve(ctx, host.Config{Dir: dir, Endpoint: addr})
```

Require both options. Use a cancellation context for shutdown. Nil means
orderly shutdown. On error return exit 1 with a safe INTERNAL failure.
Never print the error. See [local streams](../transport/README.md) for
addresses and stateless client usage. No automatic grants. An unprovisioned
server denies seat access. Title registration does not issue grants.

For a trusted operator in Go, `host.Open(ctx, dir) (*host.Server, error)`
owns the store until `(*Server).Close() error`. A seat relay gets a fixed
handler from the operator, never a selector from an incoming request.

```go
s, err := host.Open(ctx, dir) // waits for exclusive ownership or cancellation
// check err
defer s.Close()
g, code := s.Grant(table.Binding{Match: match, Seat: seat, Role: table.Principal, Create: true}, time.Hour)
// require code == ""
defer s.Revoke(g)
h := s.Handler(g)
// Bind this trusted relay's private upstream once.
err = transport.ServeConn(ctx, upstream, h)
```

* Use `(*Server).Grant(table.Binding, time.Duration) (*table.Grant, string)`,
  `(*Server).Handler(*table.Grant) transport.Handler`, and
  `(*Server).Revoke(*table.Grant)` with A. One upstream per grant.
* A checks the fixed grant under the lock before every lookup and wait
  wakeup. Only a trusted operator calls Grant. No client callback can
  introduce or change authority.
* Public lookup accepts the built-in indexes and the books admitted by the catalog. It only
  reads installed indexes. It cannot register a playable title. The
  trusted installation root is above bin/ or bin/r1/. Other installations
  supply an absolute Config.CatalogRoot or call LoadIndex(root, game, pin).
* With no game registered, an authorized new returns UNSUPPORTED, missing
  matches and unbound seat requests return NOT_YOURS. Public doctor reports
  the empty registry. An invalid binding never enables a seat operation.

## Disposable clone controls

Only disposable test drivers built with the bge_test tag have these controls.

```go
func (s *Server) TestDigest(match string) (DigestData, error)
func (s *Server) TestResample(match, seat string, seed [32]byte) (ResampleData, error)
```

Both returned structs have the JSON tags for the entire J §7 data object.
On success wrap directly in test-ctl data. DigestData fields are Seq,
StateHash, RNGCounter, OpenPrompts and ViewHashes. ResampleData fields are
Resampled, AlternativesExist, WitnessedChange and ChangedPartitions.

Use `test-ctl --json-stdin` with the test driver packet
on a fresh disposable copy, without live grants. Supply independent sample
entropy. Never select a real store. Sample once per copy. Keep the complete
clone together across invocations. Recovery verifies the original history,
reapplies the sample once at its recorded position and verifies subsequent
writes. Sampled branches skip checkpoint reads and writes. Digest reports
the effective frontier. Historical receipts remain unchanged.

Missing samplers return UNSUPPORTED. A unique world earns no credit. H
requires an unchanged observer response and an immediately changed opponent
view beyond prompt metadata. It reports the coarse label `opponent:view`
only. Later-reveal-only changes fail closed here. J must independently
witness divergence before counting a privacy case. The injected two-seat
fixture in `go test -tags bge_test -run TestClone ./internal/host` supplies
component coverage only.

Call `s.TestSetup(seed *[32]byte, canaryPrefix string)` before dispatch
and `s.TestGames()` for the registered titles. The driver owns environment
and test-ctl parsing.

Before a fresh disposable write, the tagged driver may arm
`s.TestCrashAt(match, point) error` once. The exact points are `append`,
`synced`, `checkpoint`, `cache-write` and `cache-replace`. The last three
force a checkpoint after a fresh successful append, including a terminal
write. Sampled clones deny all three. Storage exits 86 at the selected
boundary. A replay does not append or force a checkpoint. See the
[recovery tests](../../gametest/recovery.go) for restart checks.
For an ordinary checkpoint call `s.TestCheckpoint(match) error` after a
fresh successful game write, including terminal, before closing the store.
Checkpoint failure never rolls back or repeats the write.

For each disposable subprocess running the test driver, require
an explicit absolute test store, no endpoint or .bge-seat, and a trusted
test-only grant choice. Use the Open/Grant sequence above with a bounded
context. Call TestSetup after Open. Instead of serving a stream, dispatch
`reply := s.Handler(g)(ctx, req)` once, revoke, and close before exiting
or copying the store. Open waits on the store lock. First use recovers
the per-match journal under the match lock. Never reuse a grant across
Open calls. A missing grant, failed grant or mismatched binding must deny
access. `s.Handler(nil)` always returns NOT_YOURS. Never synthesize a
production grant from packet IDs. `s.Public(ctx, req)` supports only
public doctor and rule requests.

## Cross-OS trace control

This read-only method is available under `bge_test` only.

```go
func (s *Server) TestTrace(match string) (TraceData, error)
```

From a clean working directory with `BGE_TEST_STORE` set to an absolute
private disposable store, send exactly one line to the tagged driver.

```powershell
'{"v":1,"cmd":"test-ctl","op":"trace","match":"m1"}' | & $env:BGE_CHECKS_HOST test-ctl --json-stdin
```

In Mode B send the same JSON line on the private operator session after
each input. The driver calls `s.TestTrace(match)` on the running server.
No restart or extra grant is required. The host reuses verified evidence
until the next successful game write or clone resample. A cold capture
checks all successful records. A warm capture after writes reads only the
new successful records from the journal, using the seat indexes.

On success wrap `TraceData` directly in `data`. The seven JSON fields are
`seq`, `rngCounter`, `stateHash`, `viewHashes`, `decisionsDigest`,
`rngTraceDigest` and `eventDigests`. Keep all evidence private to J/X.
Serialize each input and capture as a pair. Trace always describes the
latest successful game write. For an unchanged sequence, verify unchanged
head evidence and use digests of `[]` for that input's attempts and events.
The harness computes the current input and receipt digests separately.
The attempt digest covers the entire ordered attempt array for this success,
including rejected draws. Decisions follow the configured seat order.
Events cover each seat's corresponding ordered batch, including private
acknowledgements and an empty array for each silent seat.
