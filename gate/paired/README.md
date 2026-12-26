# Paired reference runs

## Certification

Use the composed Windows command with the sibling native runner, remote
client and independent reviewer described below. Keep the private parent
and both native roots through final review. The reviewer must retain the
approved profiles and clean build identities outside producer control.
The command defaults to preparation. Every intermediate step returns 1.
Only a successful `judge` returns 0. Exit 2 blocks progress and gives a
next step. Use `--peer` to select the Linux transport configuration.

```powershell
$jobArgs = @('--game', $id, '--peer', $cfg, '--out', $job)
& "$bin/bge.exe" gate certify @jobArgs
# The reviewer freezes the exact manifest and plan before dispatch.
& "$bin/bge.exe" gate certify start @jobArgs
& "$bin/bge.exe" gate certify status @jobArgs
# After both workers close, fetch the prefix for review.
& "$bin/bge.exe" gate certify fetch @jobArgs
& "$bin/bge.exe" gate certify resume @jobArgs
# Check status again and fetch the completed pair before judging.
& "$bin/bge.exe" gate certify status @jobArgs
& "$bin/bge.exe" gate certify fetch @jobArgs
& "$bin/bge.exe" gate certify judge @jobArgs
```

For an interruption use `certify stop --side windows` or `--side linux`
with the same job flags. Check both workers, fetch and obtain independent
clearance before resuming. Never clear a failure or retry a lost launch.

The fixed plan has 10,000 inputs per OS and an exclusive barrier at 21.
Default rotation starts at zero. An explicit shorter schedule repeats in
disjoint seed spans with the registered setup weights and creators.
Both peers check the exact profiles. `Plan.Checks` pins markers and
creators for each setup. Only single-seat DEMO can omit markers.

For partitions whose occupancy varies, set the tagged game's
`GateDisclosures` to a function of `wire.Config` returning any additional
sampler labels that lack a wire seat. A non-nil callback selects independent
disclosure review even if the returned list is empty. Solo requires at least
one non-seat label. A rules actor never receives a seat, request or owner
view. An unsupported sampler fails. Every observer and frontier records an
explicit changed or unchanged world, every changed label, and the ordinary
differential probes. A marked walk must expose a real marker to its owner.

The reviewer returns one `Verdict.Privacy` row per setup, real observer and
other owner's label or non-seat label. Use `PrivacyReview.Status` of
`witnessed` for a verified change and disclosure or `no-alternative` with
a nonempty reason for an independently justified exclusion. Each row needs
its own evidence digest covering the complete paired history. Account for
every unchanged frontier. At least one positive witness for each observer
and setup is required. A missing review or a blanket exclusion blocks
certification. The single-platform privacy judge retains its strict policy.

Each native unit is a journal frame with its terminal sample and gzip
payload. Decompress the payload to read another journal frame with
`Input` (setup and seed), `Walk` and `Privacy` (gate-v1 observations)
followed by the ordinary per-input stream segment. The generic smoke
stream schema checks replay agreement. Certification additionally needs
all audited units and matching decoded proofs at every common prefix.
A rehearsal or a partial archive cannot earn a certificate.

Supply a trusted `paired.Reviewer` to `paired.Certify`, or install
`bgereview.exe` next to the command and build the Windows command with
`-ldflags "-X bge.invalid/engine/gate/paired.reviewerSHA256=$digest"`,
using the independently held lowercase SHA-256 of the reviewer.
The relay receives `reserve JOB` or `review JOB` with an absolute job
path. Read compact JSON `Proposal` or `Review` on stdin, write compact
JSON `Window` or `Verdict` to stdout with optional LF. Exit nonzero on
uncertainty. The reviewer reserves the sole successor and verifies each
native history, independent goldens, required cases and title mutations.
For final approval return `pass`, the compact manifest and last return
hashes and one distinct evidence digest per eligible mutant. All privacy
mutants and at least 90% overall must be killed. Local verdict files have
no authority. The engine ships no reviewer or approval credentials.

## Rehearsal

Use a clean, detached Windows checkout, the same tagged composed command
on both hosts, an untagged native runner and the Go remote command. Put
all three executables together outside the checkout. The remote command
must support isolated checkouts, exclusive start, sh, status and fetch.
The Linux host needs Git, Go, Bash, gzip, base64 and sha256sum. Use a
reviewed, non-secret [remote configuration](../remote/README.md) with
host, repoPath and runsRoot. Leave inputsRoot unset. On a shared host set
queueCommand, width equal to LinuxWidth and timeout in seconds, including
the queue wait, checkout and entire native window. Use gitRemote only
for a dedicated direct host.
A fresh source directory per build avoids mutating shared checkouts.

```powershell
$env:GOMAXPROCS = '4'
go build -trimpath -buildvcs=true -tags bge_test -o "$bin/bge.exe" ./cmd/bge
go build -trimpath -buildvcs=true -o "$bin/gaterun.exe" ./engine/gate/run/cmd/gaterun
go build -trimpath -buildvcs=true -o "$bin/bgeremote.exe" ./engine/gate/remote/cmd/bgeremote
$peer = @("--remote", $cfg, "--out", $job)
& "$bin/bge.exe" gate paired prepare --game DEMO --plan $plan @peer
# Checks retains the exact plan, manifest, configuration and binary identities.
& "$bin/bge.exe" gate paired start @peer
& "$bin/bge.exe" gate paired status @peer
& "$bin/bge.exe" gate paired stop --side windows @peer
# Wait until both process trees have closed.
& "$bin/bge.exe" gate paired status @peer
& "$bin/bge.exe" gate paired fetch @peer
# Only after Checks has verified the interrupted receipt and both closures.
& "$bin/bge.exe" gate paired resume --reviewed $receipt @peer
& "$bin/bge.exe" gate paired status @peer
& "$bin/bge.exe" gate paired fetch @peer
```

Use a new job directory under a trusted private parent. Paired accepts
both `--remote CONFIG` and `--remote=CONFIG`. Certification uses `--peer CONFIG`.
For `gate fast`, `--remote` remains a switch with no value.
Repeat status until both workers close before each fetch. For a synthetic
interruption use this DEMO plan as `$plan` and stop Windows during the
first unit. A worker already at the limit remains held on resume.

```json
{"Version":"paired-v1","Game":"DEMO","Policy":"gate-v1",
 "WindowsWidth":4,"LinuxWidth":4,"WindowsDelayMS":15000,"Prefix":2,
 "Seeds":[{"Setup":0,"Seed":0},{"Setup":0,"Seed":1}]}
```

Each seed runs a terminal walk with the given zero-based setup and the
registered opening seat. The optional Windows delay supports interruption
tests. The semantic plan binds the entire ordered rotation. Each G1
manifest commits the paired manifest hash plus the complete native argv,
paths, limits, environment and actual executable hashes.

### Queued Linux lifetime

The queue admits one named start per authorized Linux window. The peer
build uses `gate/paired/cmd/queueworker` as its pinned Linux gaterun.
It runs the normal native CLI with a parent-death signal on the detached
worker. The admitted parent waits for verified worker and guard closure.
On timeout the scheduler terminates its verified child and keeps the
reservation while its subreaper drains adopted descendants. The worker's
own guard handles supervisor loss through pipe EOF. A failed queue exit
blocks publication even if the last unit finished. Preserve all roots
after any uncertain launch. Run queue clients outside queued jobs.

While Linux is active, status and stop read a private pulse through the
remote client. Stop requests a token-bound boundary in that job's out
directory. Neither needs a second CPU reservation. The controller checks
the queue's assigned CPUs, revision, launch identity, final pulse digest
and exit. Private pulses contain process identities. Never publish them.

## Authority and interruption

Use `paired.Run` with an independent `Authority` and a composed catalog.
Pass `--scope FILE` at preparation with an independently approved JSON
array of `{"ID":"TESTGAME","Modes":["smoke"],"Setups":["sha256:…"]}`.
Setups are canonical config digests. An omitted list permits any registered
setup for that ID. Pin the approved inventory independently. The controller
uses the smoke stream schema. It makes no full-coverage claims.

Reserve receives the actual proposed attempt, previous return hash, complete
manifest, native identities and first unfinished index per OS. The authority
must compare against independent pins and observations, reject any failed
or uncertain history, map the parent to its own seal, check release permits
and atomically consume the one successor before returning a window. Nil
and error deny. Supply a common exclusive limit. A side at the limit stays
held. The original full native plan remains pinned while the worker seals
a stopped prefix at the bound. Crossing requires both verified prefixes
and a fresh authorization. Every interruption requires another authorization.

The built-in CLI allows DEMO and TESTGAME exercises only. After independent
review, `resume --out JOB --remote CONFIG --reviewed RECEIPT_SHA256` can
continue such an interruption up to the original bound. It cannot release
a barrier. The digest identifies reviewed bytes and does not authenticate a
reviewer. Never retry a lost dispatch, repair a damaged tree or use clear.
Preserve partial transfers and failed attempts for investigation.

## Retrying a transfer

After an interrupted download, keep both closed workers and the private
job directory. Check the interruption with the reviewer, then repeat
`gate certify fetch` with the same flags. For a rehearsal repeat
`gate paired fetch`. Only use `resume` to schedule more units after review.
A missing export acknowledgement, changed snapshot, failed job or corrupt
part blocks retrieval. Preserve the job for investigation.

Build the sibling `bgeremote.exe` from the same revision. Its optional
`fetch NAME DIR --file LEAF` retrieves one regular file directly under
`out` with the original commit, log and exit. The selected file is capped
at 64 MiB. The general whole-run fetch retains its 1 GiB limit.

Linux streams the closed tar into separate gzip files of at most 48 MiB
of raw data each. The independent freeze supplies the exact raw size and
SHA-256. The controller keeps the acknowledged export name and received
files in the attempt's private `download` directory. A retry rechecks the
closure, job, receipt and compressed digests before reusing files. Only
the missing parts travel again. Windows reconstructs the original tar
under a pending directory, checks its digest and runs the normal verifier.
Parts may split a tar member. They never define a game boundary or grant
permission to cross the first 21.

Budget for both native trees, the compressed export and download, and the
Windows archives and streams. Already compressed units may shrink very
little. Keep all these files private through independent review.

## Reading a return

Keep the original released Windows `run` and the original remote native
tree for independent inspection. Each attempt has a dispatch, an ack with
worker birth and initial pulse, and after fetch a private `ready/return`
with both observations, chain seals, terminal hashes and archive hashes.
A held side refers to the earlier unchanged archive. Active Windows exports
are at `ready/windows/run.tar` and Linux exports at
`ready/peer/out/run.tar`. The persistent Windows lock remains in place.

Fetch checks all attempts, exact archived metadata, ordered unit commitments
and the closed tail before publishing. It assembles each stream from the
committed segments and joins the terminal samples. On final completion,
`stream.Compare` reads both streams against the frozen plan and inventory.
Run status again to recheck published evidence. Protect private observations,
native process tokens, plans and streams. A reference match cannot establish
release safety, permissions on another system or the authenticity of a
consistently replaced producer and trust root.
