# Detached command runs

Build from this directory with `go build -o gaterun.exe ./cmd/gaterun`.
Use a stable, absolute executable path. Run the CLI on the OS owning the
directory. Windows requires 64-bit Windows, local WMI process creation and
a volume supporting protected ACLs. Use Linux 5.4 or later with procfs,
subreapers, pidfd support (including waitid with P_PIDFD), and a local
filesystem supporting Unix permissions, flock and POSIX record locks.
Use a private Linux directory
under WSL, not a Windows mount with emulated modes.

## Commands

```text
gaterun start  DIR PLAN.json
gaterun status DIR
gaterun stop   DIR 30s
gaterun verify DIR
gaterun kill   DIR
gaterun clear  DIR "reviewed failure and restored pinned input"
gaterun start  DIR --dummy 12 10s
```

DIR is an absolute, clean path under an existing trusted parent. Start
creates it owner-only. To resume, repeat the same start command after a
confirmed stop. A live or completed run refuses duplicate starts. The dummy
option accepts a count and duration per unit. Appending `--hold` keeps just
the submitting process alive for five minutes for the launcher-loss test.

An example plan for a Linux worker follows. Timeout is a positive integer
in nanoseconds. Supply all external inputs, optionally with expected lowercase
SHA-256. Each executable and declared input is hashed on first use and
checked on restart, finalization and verification. Keep them available.
Use immutable files, trusted executables and non-secret arguments.

```json
{
  "ID": "sample",
  "Inputs": [{"Path": "/opt/data/input"}],
  "Units": [
    {"ID": "first", "Argv": ["/opt/bin/collect", "/opt/data/input"],
     "Env": ["LANG=C"], "Timeout": 60000000000}
  ]
}
```

* Commands run directly in the generation directory. IDs are unique
  nonempty data, never path components. Commands must return zero on success
  and put the exact unit evidence on stdout. Stderr goes to a private file.
  Use idempotent units. Partial output is discarded on retry. The runner
  cannot undo external side effects or detect undeclared inputs.
* The unit environment starts with GOMAXPROCS=4, GOPROXY=off,
  GOTOOLCHAIN=local, SystemRoot on Windows and a reserved GATERUN_STOP
  path. Explicit Env entries can override the defaults except GATERUN_*.
  Avoid environment-dependent lookups. Commands spawning children on
  Windows must use `run.Command` or equivalent invisible flags at every
  level. A job contains processes but cannot make arbitrary GUI code safe.
* Start returns after the worker owns containment and has published its
  first heartbeat. The Go API accepts `Options{Worker: absoluteCLIPath}`.
  The default re-executes the current binary, which must dispatch
  `work DIR TOKEN` to `Work` and, on Linux, `guard ARGV...` to `Guard`.
  Exit immediately on return. Commands are the unit interface.
* Status returns JSON with Status, Generation, Completed, PID, Counter,
  Wall and Closed. Only a closed, verified `done` is success. Other states
  are `unknown` (including pending dispatch), `running`, `stalled`
  (heartbeat outside 20 seconds), `stopped` and `failed`. The counter
  increases within each attempt. A missed pulse invalidates that attempt.
  CLI exit zero means the requested operation succeeded. Check the JSON
  status separately. Refusal or timeout exits nonzero.
* Stop publishes a token-bound request. The current unit must finish.
  The worker acknowledges at a boundary and seals a stopped attempt.
  The result reports Acknowledged and Closed separately, even on timeout.
  Poll status after timeout. Kill explicitly requests forced failure.
  **A successful Kill only confirms the request.** Keep the reservation
  until Status reports both `failed` and `Closed: true`. A stalled or
  suspended worker may keep it indefinitely. Never escalate by PID.
* Failed runs retain FAILED and their evidence. An observer detects abrupt
  worker loss on the next status, verification or restart. After investigation
  and process closure, clear creates a numbered generation with the supplied
  reason and copies a verified prefix. An invalid prefix starts over at zero.
  Missing identity or plan metadata can prevent safe clearance. Preserve that
  directory for investigation. Changing the plan requires a new directory.

## Evidence and containment

Metadata uses SHA-256 hex, LF and canonical Go JSON. The manifest binds the
ordered plan, effective file digests, worker path, OS and architecture.
Its digest starts the chain. Each step hashes the compact Go JSON array
`[previousChain, unitID, sha256(stdout)]`. Output is synced and renamed
before the journal advances. Only the journal's verified prefix is reusable.
A crash between rename and journal update leaves an uncommitted artifact
in the failed generation. Verify recomputes the chain from ordered unit
files and checks the terminal record, PID, heartbeat, timings, diagnostics,
stop protocol and closure. Checksums detect damage. They do not authenticate
a malicious owner capable of rewriting the entire directory.

The Windows worker is launched directly by local WMI with a hidden startup
record, CREATE_NO_WINDOW and a new process group. DETACHED_PROCESS would
disable CREATE_NO_WINDOW. The worker alone holds its named kill-on-close
job. It checks job accounting before sealing a unit. Linux starts a new
session and runs each command under a subreaper. Linux Stop and Kill check
the worker's PID, birth stamp and exclusive lock on the attempt log.
Use matching controller and worker builds. Older live workers lack the
lock and cannot be controlled by the new build. Linux Kill sets FAILED
without signaling the detached worker. During a unit the worker checks the
latch every 100 ms and closes the guard pipe on failure. Abrupt worker loss
also closes the pipe. The guard verifies live child ownership through each
pidfd before signaling that same handle. There is no numeric PID fallback.
The worker and guard share a generation lock until both exit. If cleanup
is denied the guard waits for actual child exit. WSL clients must
issue commands inside the same distribution and check native closure.
Closing a host-side transport says nothing about the native worker.

## Regression map

Run `go vet ./...` and `go test -count=1 ./...` here. The real detached
subset is `go test -count=1 -run '^TestDetached' -timeout 110s .`.
For Linux, cross-build with GOOS=linux, CGO_ENABLED=0 and
`go test -c -o native.test .`, copy to a private executable Linux directory
and run `./native.test -test.v -test.timeout=110s`. The test binary serves
as the worker and unit fixture. No compiler is needed on the target.

| Earlier check or launcher behavior | Go coverage and disposition |
| --- | --- |
| selftest check_children, window_checks, windows-only mode and unsafe subprocess controls | host_windows_test.go TestNoConsole checks both creation paths. run_test.go TestDetachedResume and TestDetachedFailures use live fixtures with a console check and a real grandchild. Source scanning of a separate controller belongs with that controller. |
| static_checks label, folder, parent_path, init, raw, private ACL and links | run_test.go TestPlan, host_windows_test.go and host_linux_test.go TestPrivate. IDs never select a filesystem path, so reserved label syntax is unnecessary. Checkout placement is caller policy. |
| static_checks verify, clean, paired, mode, calibration, parallel options, child_env | run_test.go TestPlan, TestDetachedInputs, TestDetachedClear, TestDetachedResume. Pin files, commands and explicit environment. Source revision approval, special argument construction, global slot reservation and resource splitting belong to the controller. |
| static_checks event, observe, finish, noisy output, category and timing grammar | run_test.go TestDetachedNoise, TestDetachedFailures/fail, TestDetachedTamper/log and stderr. No output parsing or category-based authority. Only typed index and milliseconds enter the lifecycle log. |
| lifecycle submit before ACK, main, launch, supervise, binding, duplicate and live restart | run_test.go TestDetachedSubmitter, TestDetachedResume. Reservation precedes dispatch. Killing a held CLI after unit one is the separate two-minute proof. |
| lifecycle proc, live, inspect, recycled identity, timeout and refused stop | TestWorkerAuthority and TestPinnedChild use inert data. TestKillPending holds a stale worker through force, refused clearance and actual exit. TestDetachedFailures/ignores covers a hung unit. |
| lifecycle stop, stopped, exit classification, portable acknowledgement, fresh stop path | run_test.go TestDetachedResume, TestDetachedFailures/fail and ignores, TestDetachedTamper/stop and ack. A marker or output alone cannot acknowledge a stop. |
| lifecycle missing or altered records, fingerprint, seal, terminal, altered time and exit | run_test.go TestDetachedTamper, TestDetachedInputs and TestDetachedClear. Child exit is represented by committed success or a latch. There is no reusable child PID file. |
| lifecycle previous, closed, orphan guard, generation restart, broken child, fault, failure latch | run_test.go TestDetachedUnfinished, TestDetachedFailures, TestDetachedClear. Check the local job or native guard. No distribution shutdown or global process probe. |
| slow_close, Heartbeat, freshness during verification, permanently missed tick | run_test.go TestPulse, TestPulseDuringVerification and TestDetachedFailures/stalled. |
| dummy tick, counters, mount and pair, two concurrent OS writers | run_test.go TestDetachedResume and TestDetachedUnfinished run natively on each OS. The CLI dummy uses sealed unit counts. Cross-OS scheduling, mount challenge and evidence comparison belong to a later controller. |
