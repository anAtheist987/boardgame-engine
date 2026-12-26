# Kernel execution v0

The binding surface is [api.go](api.go) and [decision.go](decision.go).
The shared [issuers and windows](../decision.go) and [visible history](../progress.go)
are also available through their original exec aliases.
Import `bge.invalid/engine/kernel/exec`, `bge.invalid/engine/kernel` and `bge.invalid/engine/wire`.
Open constructs an isolated engine. Setup runs on the first new request.

## Private diagnostics

After a `PROVIDER_FAULT` on a bound engine, the host can call
`exec.LastFault(engine)` under the match lock. Tests can use
`fault, ok := match.LastFault()` on a gametest match. The value gives the
innermost method, affected seat, decision key when available, and the failed
check or provider text. The last fault remains until replaced or the engine
is reopened. Never send its contents to a player. Error text can contain
private game data. In-process gate captures keep it as JSON in the failed
row's private `Label` field. No diagnostic travels over the client protocol.

## Games

Expose `func Factory() exec.Factory` returning
`exec.Bind[State](provider, versions, "certified")` or use "uncertified".
Supply all kernel.Versions fields except Config. Use "storage-v1",
kernel.CanonVersion and kernel.RNGVersion. Game is the catalog ID.
Provide all Provider methods. Encode and Decode are inverse operations
over canonical versioned JSON for live state. Genesis reduces from zero S.

* Setup and Apply advance only through tx.Emit. Use wire.Canonical on
  a typed fact body. Use version 1 or higher and explicit audience seats.
  Redact returns nil,nil for no visible event. Allow registers permitted
  "event", "entity" and "panel" field shapes by kind or widget.
* Read with tx.Read(). Propagate every error immediately. Use tx.Draw
  and tx.Boundary(wire.Stop{Reason: "hidden", RuleRef: refs}) before
  inspecting private content. Use "other-seat" before handing off.
  Return exec.Reject(code,slot,refs) for rule failures before crossing a
  boundary. Empty slot is valid. A denial only reached during settlement
  is a private Provider fault. Always use Draw for random boundaries.
* Decisions supplies only active choices. Use a stable private Key and
  nonempty Context binding all decision-relevant facts. For a single
  ordered prompt set Join to "ordered" and omit Window. For any/all
  supply the same Window for each active member, plus Status.Shared
  binding common state for all. Use a separate Key per active window.
  After validating a pass, answer or seal,
  call tx.Join(pass), propagate errors and persist its returned progress
  in a fact. Join(false) crosses the independent seal boundary before
  checking readiness. Skip Join for draft edits and single ordered prompts
  without a Window.
  Status.Terminal must agree across seats. Set Where to the visible path,
  e.g. []string{"play"}. Observe leaves prompts empty.
* Expand sees the full basis for paging. Apply and Expand use key
  "ctl.amend" for registered referee repairs. Publish a referee event to
  every seat with referee (seat ID), reason and a nonempty safe summary.
  The kernel handles undo using the reserved kernel.undo fact kind.

## H and S

Call factory.Open(match,config,seed) for a new match or from genesis
on recovery. Engine.Pins() includes the digest of config. Keep the seed
and pins in S Genesis. All engine calls are serialized by H.

1. Decode via P, authorize the command and current projection, then S
   Lookup for writes. Return hits and ID conflicts before Check or policy.
2. Check(request) returns "" or a protocol code. Prepare also checks the
   basis and constructs the positioned rejection. Check membership and
   lease in H after successful Check. For wait, poll Ready under the
   lock and call Prepare after wake or expiry with fresh authorization.
3. Prepare(request,confirm) never publishes. Confirm receives the checked
   preview and returns "" or a denial code. Pass nil for unrestricted
   principal play. Referee repair requires explicit confirmation.
4. When Durable, append Request, Result and Step via S. Map Step fields
   by name without re-encoding any JSON. Only create carries Genesis.
   Reject has nil Step. On successful sync call non-nil Publish once,
   then notify and reply. Suspend on uncertain IO. Other outcomes are
   reads or ephemeral failures. Never expose Step, errors or snapshots.
5. Replay(request,result,step) on a fresh engine in verified order.
   Check pins before replay. No policy or broadcasts. Checkpoint after
   each 32 successes. Restore(payload,at) accepts the verified frontier
   Step. If invalid discard the engine and replay from creation.
