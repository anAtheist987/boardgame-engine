# Delegated seat pilot

The client process can import `bge.invalid/engine/seat/pilot` and pass a
[`seat.Handler`](../seat.go) bound to **one
delegate grant**. Use a fixed delegate relay or the trusted operator's
handler. The caller owns its lifetime. Status reports whether a delegate
exists for the seat and cannot identify the role of the calling stream.
Never supply a principal connection or switch endpoints during a run.

```go
// client is an already-bound *seat.Conn. The callbacks are local
// functions owned by the trusted client for this seat.
result := pilot.Run(ctx, client.Do, pilot.Config{
    Match: match, Seat: seat, Count: 8, WaitMS: 15000,
    Wake:      func(w pilot.Wake) { notifyHarness(w) },
    Telemetry: func(a pilot.Attempt) { recordRestrictedRow(a) },
})
```

Run serially with one active pilot per seat. Both callbacks are optional
and synchronous. Never issue commands from a callback. Cancel on takeover.
The driver has no credential, endpoint discovery, file or model API.

## Decisions and return values

* `Count` bounds confirmed writes. Zero means one. A replay resolving a
  lost reply counts once. `WaitMS` is 0–60000. Zero returns on idle,
  otherwise the pilot waits once after the current seat revision and
  fetches a fresh view on a signal. A timeout never authorizes a write.
* `Result.Count` is the confirmed count. `Result.Reason` is `limit`,
  `terminal`, `waiting`, `timeout` or `cancelled` for a normal stop. At
  the limit no additional view is fetched. Only the exact terminal path
  establishes game end. Every other stop calls Wake once and returns the
  same handoff in `Result.Wake`. Surface `uncertified` as a warning and
  stop. This driver requires a certified view.
* One own prompt, exclusively forced, must expand at root to an exact
  total of one with a complete leaf and no cursor. Mechanical prompts
  return `mechanical` with exact leaf option IDs in `Suggestions` for the
  reported basis. Other choices, mixed tags, controls, multiple prompts
  and incomplete expansions go to the harness. Recheck the basis before
  using a suggestion. Never execute fixes, labels or guidance.
* Preview the full path, deriving kind from its first step. Any stop
  (see `Wake.Stop`) or irreversible prefix returns `boundary` for explicit
  review. Immediately before a fresh commit or draft, check status at the
  same revision, live delegation, enabled policy, zero lease and L0/L1
  after overriding by the first public path element. Missing phase with
  overrides requires review. The host rechecks admission, including
  standing orders, on the actual write under lock.
* A stale basis or revision change discards the plan and refreshes once.
  A repeated basis or second stale response escalates. Other denials stop
  immediately. `Code` carries a wire code when applicable. At most two
  host fixes are retained for private display. On takeover drop queued
  work and retire the binding. A replacement delegate starts with a view.

## Recovery and telemetry

Only a matching receipt, event range, view digest and advancing revision
confirm a write. The pilot retries a lost or inconsistent write reply
once with the identical canonical packet, including command ID. The next
decision always starts with a fresh view, even after replay.

If `result.Pending != nil`, the reason is `uncertain`. Suspend new writes.
Keep the result in private process memory. `result.Pending.Request()` returns
a fresh copy of that one packet for reconciliation on the same authorized
binding. A denial after loss can hide a durable result. Never reconnect a
revoked grant, move the packet to another seat or mint a replacement ID.
If the binding is gone, leave reconciliation to the operator. The packet
is excluded from JSON. There is no recovery store across process exit.

Send each Attempt only to the restricted per-seat decision sink. Use
`json.Encoder.Encode` for one JSONL row. Rows include handoffs and failures.
Retries share trace and command IDs. Route is `pilot`, tier is `T0`, and
`outcome` records the driver disposition. Unmeasured values are null.
Total latency includes any bounded wait on that attempt. An idle return
has no decision row. Never log a whole result, wake, request or response.

## Verification

Run from the engine module.

```sh
go test -count=1 ./seat/pilot/...
go vet ./seat/pilot/...
```

The tests use scripted handlers and a framed in-memory stream with a
double upstream. CLI registration, live game play and independent
admission checks are separate integration work.
