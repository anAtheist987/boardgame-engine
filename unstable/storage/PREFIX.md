# Verified journal prefix

The private per-match directory can contain one replaceable `rules.idx`
and an optional clean-close hint, `rules.clean`.
Deleting the hint costs one journal sync on open. Deleting the index costs a
full typed scan. Deleting `checkpoint.json` too costs
replay from creation. Keep all three under the same private ACL as the journal.
Never send the files, contents or offsets to a seat or telemetry.

## What a hit proves

1. Under the existing OS lock, storage checks canonical checkpoint bytes,
   checksum and opaque payload in parallel with a bounded, speculative
   index scan. The scan uses only scratch indexes until both paths join.
   The optional `indexDigest` is SHA-256 over
   the entire index file. The separate checkpoint checksum binds it to
   pins, payload, exact offset after LF and chain digest at that offset.
   The index has no self-certifying checksum. This uses the existing
   trusted private directory and independently verified checkpoint. Like
   the journal checksums, these hashes cannot authenticate files against
   an operator deliberately rewriting and resealing all evidence.
2. The index starts with `bge-verified-prefix-v1` and match on separate
   LF-terminated lines. Bump `prefixVersion` whenever acceptance changes in
   storage or its wire decoders, including changes in derivation. Every
   further line has space-separated width including LF, body digest,
   request digest, writer seat, command ID, then zero or more sorted
   (seat, batch length) pairs. Widths give contiguous offsets. The
   ordered body digests plus the required LF bind every byte to its
   position, including the final record. Use record boundaries because
   the validator already hashed these bytes. An independent rehash when
   writing a checkpoint could bless intervening file damage.
3. Reconstruct IDs, success sequence, last success, creation offset,
   nonempty rows and cumulative events on scratch indexes. A reject has
   no batches. Check uniqueness, bounds, writer presence, total width
   and checkpoint chain digest. Group consecutive whole lines into
   256 KiB reads on the original journal handle. The reader passes each
   buffer to an idle worker or verifies it itself. Allocate one buffer per
   participant, up to four. An oversized line gets a buffer to itself and its
   worker streams the rest through that same buffer. Match every SHA-256,
   length and literal LF, including the absence of earlier LFs. Stop issuing
   work on a miss. Join all workers before either fallback or publication.
   Timestamps and file identity never establish content integrity.
4. Decode creation and the last success from verified bytes. Check
   genesis, match, pins, successful sequence and undo floor. Readback
   also compares the typed identity and request digest to both indexes.
   Adopt the scratch indexes only on agreement. For every remaining
   complete line run ordinary typed decoding, checksum, chain, history
   and duplicate checks. Quarantine only an unterminated suffix.
   Complete damage halts before recovery callbacks.
5. After all journal verification and quarantine, compare the clean hint
   described below. Run the required open barriers concurrently with
   private CheckPins, Restore and Replay. Join before returning or releasing
   the lock, even on error. A barrier error poisons the handle. An index
   miss scans from byte zero and can still restore an
   independently valid checkpoint once its boundary is verified. Invalid
   checkpoints or a declined Restore cause replay from creation. A nil
   Restore disables both the index and checkpoint. Earlier setup
   rejects remain deduplicated and never enter replay.

## Clean close

Only a successful open and an unpoisoned journal can produce a hint.
While still holding the OS lock, capture the handle identity and verified
head and close the journal. After successful close, install a private
temporary file by rename without syncing the hint. Reuse an unchanged
hint. The first LF-terminated line contains `clean-v1`, verifier ID, match,
decimal length, final body digest and file identity, separated by spaces.
The second contains the digest of the first line including LF. Linux uses
device, inode and change time. Windows uses volume serial, file index
and creation time. The reader regenerates every byte from the journal.
Under exclusive append-only ownership and durable installation, an exact
hit skips the journal sync alone. A miss syncs the journal first. Moving a
closed directory can preserve the entire hint, so Linux always syncs the
match directory and then its parent. Windows directory syncs are no-ops.
Neither a hint nor file metadata can replace prefix verification.

The kernel host refreshes a behind checkpoint at shutdown, except when
the journal contains only creation. That close still writes the hint.
Count records and use the byte boundary, since a trailing denial also
needs to enter the index even when the confirmed sequence is still one.
The same checksum and replacement path applies, without extra file or
directory sync for this optional save. A lost pair can require full
replay. Explicit and periodic checkpoints retain their original barriers.
Suspended hosts and tagged read-only clones skip shutdown cache writes.

## Writes and cost

Append still validates, writes and syncs before publishing a single
entry. The in-memory vector extends once per verified record. Explicit
or periodic Checkpoint
builds its checksum from this vector and syncs its temporary checkpoint.
It attempts a private temporary index write, sync, close and atomic
replacement before installing the checkpoint and syncing the directory.
A failure replacing the checkpoint leaves the old checkpoint usable.
A missing, older, newer or partial index just misses. Queries perform
no repairs. Closing after a query can refresh a behind checkpoint.

The file is linear in records plus visible batches, with one replacement
per checkpoint. The 16 MiB **index** limit bounds the optional vector.
Larger indexes fall back to ordinary recovery. The journal has no new
size restriction. Cold hits still read the entire covered journal.
Sparse checkpoints increase the cost of typed tail verification and
host replay. Frequent checkpoints pay for serializing and replacing
both files more often.

The checkpoint codec uses the usual typed canonical encoder on the
envelope with an empty payload. The writer inserts padded standard
base64 directly and hashes the exact unsigned object. The reader checks
every envelope byte including the two payload quotes, requires strict
padded base64 with no CR or LF, and checks the hash over the actual
unsigned bytes. The alphabet needs no JSON escaping. The full canonical
round trip remains in tests as the comparison for both codecs.
With multiple processors and 1–16 MiB of encoded payload, strict decoding
overlaps hashing after the canonical envelope check. The checksum helper
only changes the comma before the other fields, outside the payload.
Wait for both results before using the checkpoint. Outside this range
hash first to avoid worker overhead or large speculative allocations
on damaged files. The thresholds do not limit valid checkpoint sizes.

## Reproduction

Windows amd64, Go 1.27.5. From the repository root use a clean detached
worktree. The storage tests include malformed markers, forged identities,
changed event counts, swaps, same-size same-timestamp journal edits,
bad LF, damaged tails, interrupted writes and replacements, and parity
with a fresh reduction. The tagged subprocesses exit 86 at the five
crash points listed in [README](README.md).

```powershell
$env:GOMAXPROCS = '4'
$wt = Join-Path (Split-Path -Parent (git rev-parse --show-toplevel)) ('storage-prefix-' + [guid]::NewGuid())
git worktree add --detach $wt 7bf1b1b64e73fb319b3d6f23d86f8b19888045c3
Push-Location $wt
git status --short
go test -count=1 ./internal/storage/...
go test -count=1 -tags bge_test ./internal/storage/...
go vet -tags bge_test,storage_load ./internal/storage/...
go test -count=1 -tags storage_load -run '^TestCheckpointMicro$' -v ./internal/storage
go test -count=1 -tags storage_load -run '^TestPrefixMicro$' -v ./internal/storage
git status --short
Pop-Location
git worktree remove $wt
```

For the earlier second size, use pin `51beb022cb63a166308a75f487d566ba8692ef65`
with the same prefix command followed by `-args -- 512 16384`.
To exercise approximately 150 or 300 MB in the lane's heavy slot, use
`7bf1b1b` and append `-args -- 4960 28672` or `-args -- 4960 58880`.
The arguments select a checkpoint sequence and padding bytes per
projection. Large-volume runs and independent host acceptance are
reserved for the lane lead and checks lane.

## Storage observations

The synthetic counter uses real Append, checkpoints every 32 successes
and padded private projections. The test opens a closed store at the
checkpoint and after a 31-record tail. Each mode checks all offsets,
dedupe entries, cumulative rows, replayed sequence and a historical
retry. These are single same-process intervals with warm OS caches,
excluding process launch, host, game, Close and test comparisons.
The callbacks check counter state hashes. No P95 or native 5,000-decision
claim follows from these measurements.

| Pin | Prefix bytes | Index bytes | Read + verify, 1 worker (ms) | 4 workers (ms) |
|---|---:|---:|---:|---:|
| `7bf1b1b` | 4,390,822 | 23,198 | 3.557 | 2.194 |
| `51beb02` | 9,178,790 | 92,702 | 7.405 | 6.892 |

| Pin | Tail | Open, valid (ms) | Corrupt index | Missing index | Journal only |
|---|---:|---:|---:|---:|---:|
| `7bf1b1b` | 0 | 7.666 | 56.710 | 53.244 | 114.816 |
| `7bf1b1b` | 31 | 39.818 | 182.708 | 124.214 | 220.872 |
| `51beb02` | 0 | 20.125 | 147.795 | 139.189 | 316.293 |
| `51beb02` | 31 | 34.192 | 161.976 | 143.977 | 307.661 |

The next write after the 31-record tail includes both sync paths.
At `7bf1b1b`, Open 41.870 ms, Append 1.995 ms and Checkpoint 15.558 ms
totaled 59.423 ms. At `51beb02`, 29.271, 1.559 and 12.453 ms totaled
43.284 ms. Both small checkpoints were 528 bytes. Different synthetic
record sizes and scheduling affect the comparison.

The separate checkpoint test at `7bf1b1b` uses a synthetic 8,589,993-byte
file with 6,442,104 decoded bytes. Six alternating reference/current
pairs per run checked exact encoded and decoded bytes. Times below
are in-memory medians in milliseconds except the last column, which
is one complete Checkpoint including the index, file IO and sync.

| Run | Reference read | New read | Reference encode | New encode | Complete Checkpoint |
|---|---:|---:|---:|---:|---:|
| First | 49.886 | 13.151 | 27.412 | 10.096 | 3902.936 |
| Repeat | 49.358 | 14.462 | 29.934 | 11.635 | 128.305 |

The full-call outlier remains unexplained. These timers cannot attribute
the stall to a particular syscall. Measure full operations on the actual
titles with both cache states before judging the 250 ms target.

## Tagged recovery observation

The separate observer delta from `7bf1b1b` through
`61724d4a6c6dc8a4dcda8db154b2ae11d7f71a51` implements the chief's
`C4_CACHE_OBSERVER.md` ruling at `248e02a`. Reuse the clean worktree
procedure above with the observer pin and the following commands.

```powershell
go test -count=1 ./internal/storage/...
go test -count=1 -tags bge_test ./internal/storage/...
go test -count=1 -tags bge_test -run '^Test(CacheObservation.*|TaggedCrashes)$' -v ./internal/storage
go vet -tags bge_test,storage_load ./internal/storage/...
```

Use a fresh private working directory outside the store, one intended
Open per process, no existing report and a separate run from timings.
Only `bge_test` reads `BGE_TEST_CACHE_REPORT=1`. After a successful Open
and first successful Close it exclusively creates `bge-cache-report.json`
there. No retry, alternate destination or client output. Check presence,
schema and counts independently after normal process exit. Discard the
private file after inspection. Crashes and failed opens must leave none.

The fixed verifier is `bge-verified-prefix-v1`. Unset `BGE_TEST_CACHE_MODE`
for normal reuse. In tagged builds `off` denies reuse, `stale` exercises
the version comparison and `wrong-pin` denies the cache at the pin check.
They cannot enable a hit. Ordinary pin checks, typed recovery and a
separately valid checkpoint remain in effect. Reject unknown modes.

The report counts accepted prefix sequence and bytes, individually
validated complete lines, accepted restore sequence, successful replays
and successful file syncs. Open syncs the journal once on a clean hint
miss and zero times on a hit.
Quarantine also syncs the torn evidence and replacement journal, giving
three open syncs. Temp file syncs count even if later replacement fails.
Directory syncs and report IO are excluded. Cache crash points are
`cache-write` and `cache-replace` as described in [README](README.md).
The additional tagged boundaries are `before-append`, `written` (complete
line before Sync), `head-write`, `head-replace`, `marker-write` and `marked`.

## Verified read comparison

Baseline `ca0c975b282a0ba00a636cd0cf6b65e86a376008` and implementation
`2c98737934a987da3e07520ba8ab76bcd6bbd70a` share the same benchmarks.
Use the clean detached worktree procedure above at both pins. Run the
benchmark command in baseline, implementation, implementation, baseline
order. Each invocation gives three short measurements per component.

```powershell
$env:GOMAXPROCS = '4'
go test -count=1 ./internal/storage/...
go test -count=1 -tags bge_test ./internal/storage/...
go vet ./internal/storage/...
go vet -tags bge_test,storage_load ./internal/storage/...
go test -tags storage_load -run '^$' -bench '^(BenchmarkPrefix(Parse|Read)|BenchmarkCheckpointRead)$' -benchtime=70ms -benchmem -count=3 ./internal/storage
```

Windows amd64, Go 1.27.5, i7-12700KF. Median of six reported means
in ms/op on a shared machine. The parse probe builds both maps and two
seat histories from 4,096 rows with distinct digests. It includes the
immutable string copy. Preallocating the maps and line vector, parsing
fields one at a time and checking digests in fixed buffers reduced
allocations from 12,426 to 68 per parse
and allocated bytes from 5.73 to 2.97 MB.

| Component | Baseline | Implementation |
|---|---:|---:|
| Index parse | 8.00 | 3.59 |
| Uniform file, 1 worker | 13.28 | 12.80 |
| Uniform file, 4 workers | 7.79 | 5.19 |
| Skewed file, 1 worker | 13.56 | 12.95 |
| Skewed file, 4 workers | 12.29 | 6.09 |
| Uniform memory, 4 workers | 3.14 | 4.65 |
| Skewed memory, 4 workers | 8.69 | 4.76 |
| First digest wrong, uniform file | 5.94 | 0.31 |
| First digest wrong, skewed file | 11.87 | 0.44 |
| Checkpoint file IO alone | 5.03 | 4.62 |
| Checkpoint decode alone | 13.78 | 10.15 |
| Checkpoint file read and decode | 18.63 | 15.94 |

Both read layouts cover 16 MiB and 1,024 synthetic lines. Uniform widths
are 16 KiB. The skewed file has 768 lines of 4 KiB then 256 of 52 KiB.
The first-error probes time rejection by the four-worker prefix verifier
only. Open still runs the full typed scan after a miss. The checkpoint
has 6,442,104 decoded bytes. File IO alone is unchanged code and varies
with load. These are warm-cache components, excluding setup. They do
not establish cold Open latency, title P95 or 5,000-decision acceptance.

The reader trades parallel memory copies for contiguous file reads and
work distribution by available buffer. Uniform in-memory verification
slowed down. Production verification uses the file handle. Keeping the
256 KiB buffer bounds live journal scratch at 1 MiB. The LF scan remains
necessary to reject an embedded delimiter even under a matching digest.

Additional controls run on the implementation pin are below. The timing
overlay needs no anchor changes. `PrefixVerify` includes all worker joins
inside `PrefixLoad`. `CheckpointRead` includes both checks under the lock.

```powershell
go test -count=1 -tags bge_test -run '^Test(CacheObservation.*|TaggedCrashes|PrefixReadBoundaries|PrefixFieldValidation|CheckpointCanonicalBytes)$' -v ./internal/storage
go test -count=1 -tags storage_load -run '^TestCheckpointMicro$' -v ./internal/storage
go test -count=1 -tags storage_load -run '^TestPrefixMicro$' -v ./internal/storage -args -- 32 512
python -B -c "from pathlib import Path; from docs.swarm.lanes.kernel.speed.timers import measure; sites=measure._storage(Path.cwd()); print(sorted(p.name for p in sites))"
```
