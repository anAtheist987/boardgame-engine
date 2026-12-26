# Single-platform gates

The composed binary uses `bge gate` with the same capture and judge arguments.
Supply terminating configurations in `plugin.Game.GateSetups`. A registration
without setups is unavailable. The standalone `bgegate` command registers
DEMO and TESTGAME, with mutant selection only in its tagged build.
Use the registered wire ID exactly. Case is significant in every command,
including paired preparation, inventory checks and replay.

For checkpoint certification, start with `bge gate certify --game ID`.
The command names the next prerequisite. See the [paired controller](paired/README.md#certification)
for the complete workflow and independent review contract.

## Local fast check

Start PowerShell in the public engine module (`engine/`, beside its `go.mod`).
Its `./cmd/bge` registers DEMO. The fixture command `bgegate` has no `fast`.
Use a fresh private directory for each run and let `fast` create `--out`.

```powershell
$run = New-Item -ItemType Directory -Path (Join-Path $env:LOCALAPPDATA "gate-$(New-Guid)") -ErrorAction Stop
$bge = Join-Path $run.FullName 'bge.exe'
$out = Join-Path $run.FullName 'evidence'
go build -tags bge_test -o $bge ./cmd/bge
if ($LASTEXITCODE -ne 0) { throw 'Build failed' }
& $bge gate fast --game DEMO --seeds 2 --source ./examples/demo --out $out
$fastExit = $LASTEXITCODE
```

For each `<kind> evidence <path>` line, paste just the full path without quotes
(e.g. the directory ending in `\invariants`). Use the same executable on the
same platform. Neither the evidence root nor a `setup-N` parent is a bundle.

```powershell
$bundle = Read-Host 'Paste the printed gate directory'
& $bge gate judge $bundle
$LASTEXITCODE
```

`fast` distributes `--seeds N` games per gate across setups (default 200).
Each scheduled setup gets three bundles, under `setup-N` for multiple setups.
Keep the executable, plan hashes and intact bundles private. Each `plan.json`
records the exact configurations, nondefault creators and ordered seeds.
Single gates start a fresh capture with seeds 0 through `N-1` per setup
(default 1). They ignore custom seed ranges. To repeat a custom schedule,
run the same `fast` command with the original binary and a fresh output root.

Pass the state, reducers and game-owned helpers to `--source`. Once per run,
`conformance.StateImports` scans all non-test Go files recursively, even under
inactive build constraints. Direct reflect or unsafe imports (including aliases),
empty, unreadable or linked trees and malformed import blocks fail. You own
tree completeness. Without a root it prints `state-imports not-checked (no --source)`.
This check is separate from gate-v1 evidence. Remote paths use the remote checkout.

The composer can supply `plugin.Game.GateLimits` or pass an adapter's
`Registration()` to bgecmd. Fast uses the supplied Decisions and Breadth
(default 2000 and 1024). Decisions are capped at 2000. Set FastSeeds to
change the default total or pass an explicit count on the command line.
The default schedule visits configurations in turn from seed zero.
A registration can set one `plugin.SeedRange{First, Count, Stride, Creator}`
per setup in GateSchedule. The count selects the requested prefix in
ascending seed order. Duplicate seeds and overruns are refused. Creator
selects the opening seat without changing the roster. It defaults to
`Seats[0]`. A script specifies its creator in the opening request.

Check `state-imports fail` first, then find the first problem in setup order
(conformance, invariants, privacy). Fast continues after individual failures.

- After `<kind> capture failed`, read `attempted setup-N path <path>` for
  the zero-based setup and attempted directory, even without `--out`.
  Only `<kind> evidence <path>` identifies a literal sealed bundle path.
  Match the header at the start of the line. The same words can occur in a name.
  For either literal path, run `$dir = Read-Host 'Directory'` in PowerShell,
  paste only the path without adding quotes, then use `Test-Path -LiteralPath $dir`
  from the original working directory. Never evaluate a pasted path as code.
  `attempted setup-N escaped path` and `<kind> escaped evidence` introduce
  Go-quoted diagnostics for non-graphic characters or invalid UTF-8. Do not
  paste these values as paths. An attempted directory may be absent or incomplete.
  Keep any files private, skip that directory in `judge` and retry in a fresh
  root after fixing the cause.
- `judge refused` means verification or verdict output failed. Check the exact
  directory and producer.
- A JSON `Status` of `fail` or `partial` is a verdict on a sealed bundle. Read
  `Category` after the plan hash. The privacy summary repeats only the status.

Fast requires `pass` except for DEMO privacy (`not-applicable`, exit 1 from
`judge`). A fast pass covers only exercised cases. Common privacy results follow.

| Status | Category | Next step |
|---|---|---|
| `unavailable` | `bge_test` | Repeat fast with the tagged binary in a new output directory. |
| `not-applicable` | `no-partitions` | For a private game, register the setup's partitions with `GatePrivacy` below. |
| `fail` | `canary-missing` | Check that the marked loader puts each token in a reply to its owner. |
| `fail` | `witness-missing` | Check that `TestResample` reports the exact label and changes the owner's view for each unseen partition at every step. |
| `fail` | `probe-coverage` | Check each observer and step for missing view, wait, log or unchanged-state checks. Restore omitted request comparisons and next-write draw checks. |
| `fail` | `canary` or `differential` | Trace the misplaced token or compare the same observer request in both worlds. Fix any disclosure and keep the failing case as a regression. |

A legally empty hand or a secret nobody has chosen yet cannot yield a
changed witness at that step. Keep the fast failure and every seed.
The tagged game's `GateDisclosures` selects separate [paired review](paired/README.md#certification).
The independent reviewer must explain every unchanged step and supply a
distinct evidence digest over both histories for each setup, observer and
unseen label. Each needs a verified change and disclosure (`witnessed`) or a justified
`no-alternative`. Each observer still needs a positive witness per setup.
Review cannot waive sampling, excuse leaks or change the fast verdict.

In a file built with `//go:build bge_test`, set
`g.GatePrivacy = func(cfg wire.Config) (plugin.GateMarkers, error)`.
Return the complete slice of `plugin.GatePartition{Owner, Label, Token}`
in `Partitions` and a fresh marked factory loader in `Load`. Match the
exact configuration and ordinary version pins. Use a seated owner and
`wire.ValidID` for both owner and label. Labels must be unique and match the
sampler. Tokens must be nonempty, unique and visible only to their owners.
Reject unsupported setups. See `testgame.Markers` for an example.
The ordinary loader stays unchanged. With tagged `GatePrivacy` and multiple
setups, single-gate `privacy` writes one bundle per `setup-N` and stops on
the first command error. A negative verdict alone does not stop it.

## Exit codes

| Command | 0 | 1 | 2 |
|---|---|---|---|
| conformance, invariants, privacy | Sealed capture, including negative verdicts | — | Usage, setup, capture or privacy verification/output error |
| judge or standalone reader | Verified pass | Fail, partial, not-applicable or unavailable | Usage, refusal or local verdict output error |
| fast | All required checks passed, allowing DEMO's empty privacy inventory | Negative, partial, unavailable, unreviewed empty inventory or failed source check | Usage, setup, capture, refusal or verdict output error |
| certify | Independent final pass | Progress only | Missing prerequisite, refusal or failed review |

With `--remote`, the wrapper streams output and returns the remote status
after fetching evidence. Transport and fetch errors also return nonzero.
The wrapper fetches only evidence, leaving out the tagged Linux executable.
Windows `bge.exe gate judge` refuses those bundles. Local judging checks
executable hash, tags, source and platform.

For independent review, retain the executable and plan hashes under reviewer control. Build
with VCS stamping in a clean checkout for a revision pin. Unstamped builds
(including some `go run` binaries) identify source by build digest only.

```powershell
go run ./gate/judge/cmd --binary REVIEWED_SHA256 --tags bge_test --plan REVIEWED_PLAN_SHA256 DIR
```

Omit `--tags` for an ordinary producer. The standalone reader links no
game or producer code. An unkeyed hash chain detects damage and mixing.
It cannot prove the origin of a wholly replaced, consistently rehashed
bundle. Never use plan or binary claims inside a bundle as external trust.

`go run` may wrap a nonzero status. An ordinary build can check conformance
and replay. Crash recovery is partial without the tagged twin. Privacy requires tagged
resampling and marked partitions, and no hidden partitions earns no credit.
Coverage counts actions actually chosen. Missing lists absent capabilities.
These are local gates over the exercised cases. Timing, cross-platform
agreement, external sinks and full certification require separate review.

## Title contract

Supply a fresh factory and terminating setups. Preserve the roster order.
Register the adapter and its trusted version pins together in the command.

```go
a := gate.Adapter{
    Game: testgame.Plugin(),
    Setups: []wire.Config{testgame.Config()},
    Limits: gate.Limits{Decisions: 128, Breadth: 1024},
}
r := play.Run(a, 0, 7, play.Options{})
```

Seed n derives SHA-256 of ASCII `gate-v1/n` (decimal n). This seeds both
the match and the separate ChaCha8 policy stream. Each seed runs every
setup in order. A non-nil script supplies a fixed positive tape starting at
new. Views are additionally read at each boundary. Fixed tapes give partial
coverage. A stalled walk, panic, depth over 64 or exhausted bound fails.
Audit visits each discrete option, all pages and legal ranged samples.
Ranges allow up to 32 attempts for cross-slot constraints, bounded by
breadth. The walker simulates durable deduplication in memory. The tagged
`play.CLI` uses actual granted host streams and one ordinary client process
per request. `play.Event.Step` is operator-only material.

Use `conformance.Capture` for observations, `invariants.Capture` for the
same plus fault children. A tagged executable using the latter must dispatch
its private child entry point to `invariants.Child` with the matching factory.
The child creates a fresh disposable store under a new working directory.
Restore checks normalized codec round trips. For direct pre-normalization
inspection, wrap a typed provider in `conformance.Codec` at bind time.
An opaque factory cannot expose raw Encode bytes.

Privacy uses the tagged Provider extension on restored clones. Pass a
marked factory and one distinct token and label per owner/partition to
`privacy.Capture`. Each anchor needs a changed authorized owner view for
each declared unseen partition. This strict profile assumes reachable
alternatives at every anchor. A title without such a witness cannot pass.
Compare all actual observer read probes, wait and full log pages, plus
deterministic writes through the first boundary and draw-stream digests.
Only client-wire responses are in scope. Keep the directory private even
when a test fails. Never print or publish its raw rows.

## gate-v1

This is a versioned single-platform format. H is bare lowercase SHA-256
hex over exact bytes. JSON uses compact Go encoding/json struct order,
including normal HTML escaping. Each JSON line ends in LF. Both readers
reject extra files. The writer creates a new directory and publishes synced
temporary files by rename, checkpoint last. A missing seal is incomplete.

* `plan.json` binds gate, variant, producer identity, immutable version
  pins, canonical setup bytes, script hashes or seeded policy, explicit
  seeds, limits and partitions. Config is bound per setup by the complete
  canonical configuration instead of a single match pin. `plan.sha256`
  is H(plan file), without LF. A script hash covers compact JSON of its
  ordered request array without LF. Only nondefault opening seats appear in
  the optional `Creators` object keyed by zero-based setup index within that
  bundle. The reader checks membership and compares the observed new seat.
* `units/00000000.unit` onwards and `checkpoint` use H(body), LF, body.
  A unit body starts with metadata binding Plan, Previous, Binary, Index,
  Setup, Seed, Reason, Decisions and Coverage. Remaining lines are observation
  rows. Genesis is H(compact checkpoint JSON without LF, Count zero and
  Tail empty). Previous thereafter is H(previous body). The final checkpoint
  binds Plan, Binary, Count and the final body hash as Tail.
* The row schema is defined by `evidence.Row`. Request and Reply contain
  exact wire bytes without LF. Exit zero is omitted. Successful steps bind
  Seq, state hash A, first stop Label and the difference between accepted
  draws and random stops. Replay, restore and codec rows compare A and B
  digests. Settle rows bind a leaf preview request to a discarded write
  proposal's response. Crash rows bind the actual retry, process exit,
  fault label and cold state digests. Differential rows bind observer Seat,
  Seq, original and alternate hashes or exact observer replies. World and
  witness require divergence. Pair, draws and unchanged require equality.
  Every observation inherits the producer, setup, gate and seed through
  the containing unit and plan. No raw private checkpoint is exported.
