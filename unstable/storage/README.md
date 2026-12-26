# Authority rules journal

Import `bge.invalid/engine/unstable/storage` from H. One trusted private directory per match,
separate from table state. H maps match IDs to safe, distinct directories
and holds its own match mutex across authorization, lookup, policy, K,
append, snapshot swap and notification. Never expose files, offsets, errors
or recovery callbacks to clients. On Windows use a private parent ACL.
Linux files are created 0600 under a 0700 directory.

```go
s, err := storage.Open(dir, match, storage.Recovery{
    CheckPins: checkPins, // func(storage.Pins) error
    Restore: restore,     // optional func(create, at storage.Record, payload []byte) error
    Replay: replay,       // func(storage.Record) error
})
// After successful Open, defer s.Close(). Under H's match mutex:
// Authorize the write AND current access to its projection before every Lookup.
prior, found, err := s.Lookup(req) // wire.Request -> wire.Response, bool, error
// ErrIDReuse on changed digest. found means return prior with prior.ExitCode().
// Only after a miss and admission, prepare a detached candidate and reply.
err = s.Append(storage.Record{Request: req, Result: reply, Genesis: genesis, Step: step})
// Only nil permits publication. Append never returns cached material.
err = s.Checkpoint(payload) // optional opaque []byte for current confirmed head
rows, err := s.Rows(seat) // []storage.Row, one per nonempty batch
rec, err := s.Read(rows[0].Offset) // after checking length, private record for H/K
```

See [types.go](types.go) for all fields and errors. Open takes a nonblocking
OS lock on `rules.lock` until Close. ErrLocked means another owner.
ErrUnknown after an uncertain append requires suspension, close and recovery.
ErrStore includes damaged complete lines. ErrPinned freezes unavailable
builds or divergent replay. Discard any partial recovery state on Open error.
No policy, endpoint or admission data is accepted. H passes only decoded
game writes and definitive game outcomes. Lookup returns a fresh copy with
`replayed:true`, including for definitive rejects. H must reauthorize even
after restart. There is no automatic retry.

## Private format v1

Each `rules.jsonl` line is a canon-v1 object plus LF. Fields are `kind`
(create, commit or reject), `prev` (null initially, otherwise digest of the
entire previous object including checksum, without LF), `request` (identity
and replay input), `requestDigest`, `result` (original wire response, exit
derived by P), optional `genesis`, optional `step`, and `checksum` (digest of
the object without checksum). Only creation has genesis with pins and 32
private seed bytes. Pins.Config is wire.Digest(req.Config). Every success
has step with seq starting at 1, undoFloor, stateHash, facts, opaque non-null
canon-v1 random, issued and projections, plus batches of unnumbered visible
events by seat. Omit silent seats. Reject has neither genesis nor step.
Definitive setup rejections before creation enter dedupe only. Creation
still starts at seq 1 and is the first record passed to game replay.
Rows give byte offsets, successful seq and cumulative event counts. Derive
rev from one-based row rank. Only the journal is authoritative.

Open verifies the entire log even with a checkpoint. With a bound
[`rules.idx` prefix](PREFIX.md) it rehashes every covered line, checks
every LF and derives both indexes before verifying the complete tail.
Otherwise it runs the ordinary typed verifier from byte zero.
Preserve an unterminated suffix in a private `rules.torn-*` file before
atomically installing the verified prefix. Never truncate the log or skip
a damaged complete line. CheckPins must verify the installed game and data
pins before use. Replay checks each success in order on private scratch state,
including choices, draws, observations and digests. No admission or broadcast.
Replay of create starts fresh. An optional checksummed `checkpoint.json`
binds opaque bytes to pins, byte offset just after LF, and prefix chain digest.
Restore validates against creation and the last successful record at that
boundary. On invalid checkpoint or Restore error replay from creation.
Otherwise replay only the suffix. Checkpoint failure never rolls back a commit.

### D1 binding for H and K

`Step.Facts json.RawMessage` is required. Supply `wire.Canonical(facts)` or
`[]` for an empty ordered array. Each private fact is exactly
`{kind:ID,ver:Pos,ruleRef:Refs,audience:ID[],body:object}`. Use distinct
audience IDs in byte order, or an empty array for internal facts. The Provider
validates closed variants and transitions. Replay reduces facts only and
never calls Apply. Rejects rebuild dedupe without a Replay callback.
H calls Checkpoint after successful Append when `step.Seq % 32 == 0`,
including creation in the count. S never schedules a checkpoint.

Run `go test -count=1 ./internal/storage/...` at the module root.

## Crash testing for H

Only `-tags bge_test` exposes `(*Store).TestCrashAt(point string) error`.
Arm one store before the next matching operation. Unknown names return
ErrInvalid. The test process exits with code 86 on `append` (partial line),
`synced` (after log sync, before publication), or `checkpoint` (after temp
file sync and close, before replacement). Two further Checkpoint points
are `cache-write` (partial temporary index) and `cache-replace` (index
installed, old checkpoint still present). H explicitly calls Checkpoint
for all three checkpoint cases. Production has no selector, control
endpoint or exit hook.

## Cold recovery at 5,000 successes

Benchmark pin `6ce2856` adds an opt-in test to storage at `c17038c`. Run from
the repository root in PowerShell to measure the current storage and wire.

```powershell
$env:GOMAXPROCS='4'
go test -count=1 -tags storage_load -run '^TestColdRecovery$' -v ./internal/storage
```

The comparison below holds public wire at `c17038c` across all three storage
pins. Wire changed concurrently in the shared tree. To repeat the comparison
at each storage pin, use a Go overlay for the original wire files. This
PowerShell example creates a disposable directory under `internal/storage`.

```powershell
$env:GOMAXPROCS='4'
$pin = (New-Item -ItemType Directory -Path "internal/storage/.wire-$([guid]::NewGuid())").FullName
git archive --format=tar -o "$pin/p.tar" c17038c -- kernel/wire
tar -xf "$pin/p.tar" -C $pin
$replace = @{}
foreach ($f in Get-ChildItem -LiteralPath kernel/wire -Filter '*.go') {
    $replace[$f.FullName] = ''
}
foreach ($f in Get-ChildItem -LiteralPath "$pin/kernel/wire" -Filter '*.go') {
    $replace[(Join-Path $PWD "kernel/wire/$($f.Name)")] = $f.FullName
}
[System.IO.File]::WriteAllText("$pin/overlay.json", (@{Replace=$replace} | ConvertTo-Json))
go test "-overlay=$pin/overlay.json" -count=1 -tags storage_load -run '^TestColdRecovery$' -v ./internal/storage
if ((Resolve-Path -LiteralPath $pin).Path -eq $pin -and
    (Split-Path -Parent $pin) -eq (Resolve-Path -LiteralPath internal/storage).Path -and
    (Split-Path -Leaf $pin) -like '.wire-*') {
    Remove-Item -LiteralPath $pin -Recurse
}
```

The test builds a temporary journal through Append and Checkpoint every 32
successes, including creation. A advances a counter with one fact per write.
B sees only creation. Each of 20 fresh processes opens the same files once,
checks the pins, restores 4,992 and reduces exactly eight transitions through
5,000. Outside the timer it checks six original receipts and replies, both
seat indexes, every offset and dedupe digest, and the final head. The parent
checks that neither file changed. No timing threshold runs in CI.

Windows 11 build 26300, i7-12700KF, Go 1.27.5 windows/amd64, GOMAXPROCS=4.
The OS file cache was allowed. Windows intervals use QueryPerformanceCounter
because time.Now rounded some short callbacks to zero. The 7,743,643-byte
JSONL file including LF has SHA-256
`c925b5b949bbef3de1ef161c448d34ece09db65cababd84055ef8237c67b98bd`.
The 444-byte checkpoint has SHA-256
`02803063742ee65cd12da173850c65e7ed4152afe07d6f3465bf907c8818794f`.

Each cell gives P50 / P95 in milliseconds, nearest ranks 10 and 19 of 20.
The file sizes and digests matched in all three runs.

| Phase | Baseline `6ce2856` | One encoding `bc991e2` | Bounded decode `c6da978` |
|---|---:|---:|---:|
| Open through return | 1051.611 / 1203.396 | 752.661 / 809.628 | 394.346 / 494.261 |
| Start through CheckPins including verification, indexes and sync | 1049.478 / 1200.531 | 750.910 / 806.589 | 392.031 / 490.168 |
| Checkpoint reads and Restore | 1.003 / 1.542 | 0.919 / 1.342 | 0.907 / 1.427 |
| Tail including reads and Replay | 1.486 / 2.293 | 1.095 / 1.729 | 1.108 / 2.360 |
| Reduction callbacks alone, included in tail | 0.055 / 0.081 | 0.052 / 0.100 | 0.055 / 0.084 |
| Separate serial pass, decode and chain check | 796.884 / 852.426 | 571.815 / 605.076 | 562.450 / 610.041 |
| Separate serial pass, record validation | 80.410 / 86.952 | 78.388 / 83.935 | 76.513 / 85.673 |
| Separate serial pass, prior lookup and index including line hash | 13.479 / 14.353 | 12.496 / 13.884 | 12.218 / 13.693 |

Open interleaves verification and indexing. After timing it, each child times
the same operations on the in-memory lines with fresh indexes. Those rows
exclude file IO and have different cache and GC conditions. They do not sum
to Open. Each row is ranked independently.

Full-line decoding dominates the serial measurements. The first change
canonicalizes the unsigned line once, verifies the checksum and compares the
exact leading checksum member and remaining bytes. The second uses a 64 KiB
reader and up to min(4, GOMAXPROCS) decoders, including the caller. Each
batch ends at 64 lines or after reaching 128 KiB, allowing an oversized line.
Workers join before serial error handling, chain, ID, validation and index
checks. This adds batch memory and scheduling but cut P95 a further 39%
without a persistent pool, a new format or a second source of truth.

**At `c6da978` the 250 ms P95 cold command budget was missed.** Storage alone took
494.261 ms P95, down 59% from baseline. The full-log path through CheckPins
still took 490.168 ms P95. More checkpoints would still require full
verification and indexing. Review canonicalization and wire decoding with the
kernel lead before further changes. This microbenchmark excludes process
launch, Close, host, real game state and command execution. OS scheduling and
other work on the shared machine can affect the percentiles.

### Follow-up with wire `117c5ef`

**Open finished under 250 ms P95 in one of two runs.** At `7b7ad43` it
measured 208.599 and 301.869 ms P95. The baseline and repeat ran back
to back and showed a 44% P95 reduction. This does not establish the
end-to-end command budget. All runs used the same machine, Go version,
20-process test, checkpoint frontier and file digests above. The older
table used a different wire pin.

| Milliseconds, P50 / P95 | First `7b7ad43` | Baseline `c6da978` | Repeat `7b7ad43` |
|---|---:|---:|---:|
| Open | 194.922 / 208.599 | 382.006 / 542.429 | 230.373 / 301.869 |
| Through CheckPins | 193.505 / 207.376 | 380.354 / 540.702 | 229.175 / 300.519 |
| Restore | 0.587 / 0.696 | 0.662 / 0.856 | 0.596 / 0.935 |
| Tail | 0.770 / 1.335 | 1.010 / 1.698 | 0.750 / 1.459 |
| Separate serial decode | 344.484 / 383.456 | 505.504 / 572.755 | 399.783 / 428.849 |
| Separate serial validation | 27.455 / 31.716 | 67.525 / 78.561 | 33.703 / 38.102 |
| Separate serial indexes | 9.643 / 10.592 | 10.974 / 12.602 | 10.859 / 11.485 |

The initial allocation profile attributed 44% of sampled bytes to the
unsigned line's `wire.Canonical` call. It reparsed the request and result.
Both wire decoders still run on every accepted line. Once they check the
syntax, schema, Unicode and integers, storage can reuse compact, unescaped
wire bytes with strictly increasing object keys. Anything outside that
subset goes through the original full canonical encoder. The private
envelope always goes through that encoder at its original nesting depth.
Storage still compares every byte, both digests and the chain.

Workers take the next available packet and reuse a decoder only after
exact consumption. The step check uses the already verified raw facts,
requires all five exact keys and validates typed values. Writer events
are compared field by field after both sides have been decoded to the
same scalar types. Workers join before ordered errors, history checks
and indexing. Append still checks identity before validating facts.

Separate CPU and allocation profiles used eight Open/Close cycles in one
process over the existing fixture with a successful Restore and no-op
Replay. Per-cycle `runtime.MemStats` deltas fell from 278,380,122 to
168,606,193 allocated bytes and from 5,539,747 to 3,064,206 allocations.
These diagnostics are excluded from the cold timings. In two profiles
of `7b7ad43`, `wire.DecodeResponse` accounted for 22–27% of CPU samples
and about 36% of allocated space. For more headroom, P could check canonical spelling
while binding a packet and hash the verified canonical view bytes directly
for the receipt. That would require review by the wire owner.
L2 still needs independent acceptance and host command measurements.

To compare with the same tests, start at `7b7ad43` with wire `117c5ef`.
Use a disposable overlay as above, this time replacing only storage code.

```powershell
$env:GOMAXPROCS='4'
git diff --exit-code 117c5ef -- kernel/wire
if ($LASTEXITCODE) { throw 'Wire differs from the comparison pin' }
$pin = (New-Item -ItemType Directory -Path "internal/storage/.baseline-$([guid]::NewGuid())").FullName
git archive -o "$pin/base.tar" c6da978 -- internal/storage/record.go internal/storage/recover.go internal/storage/facts.go internal/storage/store.go
tar -xf "$pin/base.tar" -C $pin
$replace = @{}
foreach ($f in Get-ChildItem -LiteralPath "$pin/internal/storage" -Filter '*.go') {
    $replace[(Join-Path $PWD "internal/storage/$($f.Name)")] = $f.FullName
}
[IO.File]::WriteAllText("$pin/base.json", (@{Replace=$replace} | ConvertTo-Json))
go test "-overlay=$pin/base.json" -count=1 ./internal/storage
go test -count=1 ./internal/storage
go test "-overlay=$pin/base.json" -count=1 -tags storage_load -run '^TestColdRecovery$' -v ./internal/storage
go test -count=1 -tags storage_load -run '^TestColdRecovery$' -v ./internal/storage
if ((Resolve-Path -LiteralPath $pin).Path -eq $pin -and
    (Split-Path -Parent $pin) -eq (Resolve-Path -LiteralPath internal/storage).Path -and
    (Split-Path -Leaf $pin) -like '.baseline-*') {
    Remove-Item -LiteralPath $pin -Recurse
}
```

<details>
<summary>Reproduce the separate Open profiles</summary>

Before removing the overlay directory above, use this temporary test in
`internal/storage/zz_r1_profile_test.go`. The first invocation prepares the
journal under the overlay directory. Profile only subsequent invocations.

```go
//go:build storage_load

package storage

import (
    "fmt"
    "os"
    "runtime"
    "testing"
)

func TestR1ProfileOpen(t *testing.T) {
    if n := len(os.Args); n < 3 || os.Args[n-2] != "--" { t.Skip("supply the temporary journal directory") }
    dir := os.Args[len(os.Args)-1]
    if _, err := os.Stat(dir); os.IsNotExist(err) {
        s := openTest(t, dir, hooks())
        for i := int64(1); i <= loadWrites; i++ {
            appendTest(t, s, loadRecord(t, i))
            if i%32 == 0 {
                if err := s.Checkpoint([]byte(fmt.Sprint(i))); err != nil { t.Fatal(err) }
            }
        }
        closeTest(t, s)
        return
    }
    h := hooks()
    h.Restore = func(_, at Record, _ []byte) error {
        if at.Step.Seq != loadFrontier { t.Fatal("checkpoint") }
        return nil
    }
    var a, b runtime.MemStats
    runtime.ReadMemStats(&a)
    for range 8 {
        s, err := Open(dir, "m1", h)
        if err != nil { t.Fatal(err) }
        if s.seq != loadWrites { t.Fatal(s.seq) }
        closeTest(t, s)
    }
    runtime.ReadMemStats(&b)
    t.Log((b.TotalAlloc-a.TotalAlloc)/8, (b.Mallocs-a.Mallocs)/8)
}
```

```powershell
$argsOpen = @('-count=1','-tags','storage_load','-run','^TestR1ProfileOpen$','-v')
go test @argsOpen ./internal/storage -args -- "$pin/journal"
foreach ($name in 'base','new') {
    $opts = @()
    if ($name -eq 'base') { $opts += "-overlay=$pin/base.json" }
    go test @opts @argsOpen -o "$pin/$name.exe" -cpuprofile "$pin/$name.cpu" -memprofile "$pin/$name.mem" ./internal/storage -args -- "$pin/journal"
    go tool pprof -top -cum "$pin/$name.exe" "$pin/$name.cpu"
    go tool pprof -top -cum -alloc_space "$pin/$name.exe" "$pin/$name.mem"
}
Remove-Item -LiteralPath internal/storage/zz_r1_profile_test.go
```

</details>
