# Trusted match operator

L2 routes `bge operator` to `console.Run(ctx, args, in, out) int` before the seat parser. Pass arguments after `operator` and a context canceled on interrupt or termination. The function owns its host, relays and foreground harnesses. It leaves the supplied streams open. Use a fresh, unbound operator shell and a private local store outside Git.

## Start and play

From the repository root in PowerShell, with the operator and play routes installed, run

```powershell
$env:GOMAXPROCS = '4'
go build -o bin/bge.exe ./cmd/bge
$store = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
.\bin\bge.exe operator --store $store -m m1 --game DEMO --human A
```

On POSIX systems run

```sh
export GOMAXPROCS=4
go build -o bin/bge ./cmd/bge
store=$(mktemp -d) && ./bin/bge operator --store "$store" -m m1 --game DEMO --human A
```

Keep this operator terminal open. Copy the **one printed line** for each human into a separate unbound PowerShell window on Windows or POSIX shell on Unix. The operator supplies real absolute paths for the seat directory and executable. The line has one of these forms.

```powershell
Push-Location -LiteralPath 'C:\Temp\bge-human-example' -ErrorAction Stop; try { & 'C:\Tools\bge\bge.exe' play -m m1 -s A } finally { Pop-Location }
```

```sh
(cd '/tmp/bge-human-example' && '/opt/bge/bin/bge' play -m m1 -s A)
```

In play, type `1` then `y` on separate lines to finish DEMO. In the operator terminal, type `status` to list local binding states. Type `stop` or close stdin to retire all bindings. Cancellation and retirement of the last seat also end the session. Confirmed progress survives stop in the private `--store` directory. Repeat the same operator command with the same store to resume. Copy the new lines. Old endpoints and old grants cannot be reused.

## Arguments and limits

```text
bge operator --help
bge operator --store DIR -m MATCH --game GAME [--config FILE]
             [--human SEAT]... [--agent SEAT]... [--launcher EXE] [--ttl DURATION]
```

- Use separate flag and value arguments. Assign each seat exactly once across humans and agents. IDs are case-sensitive v1 IDs. All-human, mixed and all-agent rosters are supported. Only `--human` and `--agent` repeat. No seat, role, grant, store or launcher is inferred from the environment.
- Only single-seat DEMO may omit the file. For seat A the default is `{"scenario":"single","seats":["A"],"variants":{}}`. For an explicit file, save that one UTF-8 object without a BOM and append `--config demo.json`. The file and complete v1 creation packet each have a 1 MiB cap. The installed provider checks setup in memory before opening the store. Only the host publishes real creation. Recovery checks the title and exact config including ordered seats under the exclusive lock. A competing operator waits for release or cancellation.
- `--ttl` is a positive Go duration such as `30m`, default `8h`, measured separately from each grant. Allow time for setup and play. There is no automatic extension. Each human gets a private temporary directory with a single `.bge-seat`. Shutdown removes the binding and deletes the directory only if empty. If you saved an action JSON or other files there, they stay in that directory. Copy them to permanent storage if needed. A resumed seat gets a fresh directory.
- An operator invocation refuses any existing `.bge-seat` in its working directory or a set `BGE_ENDPOINT`, `BGE_MATCH` or `BGE_SEAT`, including broken or empty bindings. Local help is always available. Seat relays have no operator controls or creation capability. This is the cooperative same-user model of DESIGN §10.1. It cannot isolate a hostile local process with access to the same account.
- Use `--launcher` exactly when assigning agents. Supply one trusted, absolute foreground executable for every agent, with no arguments or shell. The launcher requires an executable named `bge` (`bge.exe` on Windows) in a trusted directory. It passes the seat and match IDs, a fresh private relay, a clean workdir and a restricted environment. The harness must issue a fresh view before writing and must never detach or leave descendants. See [launcher](../../seat/launcher/README.md).
- An explicit agent assignment enables autonomous L0 play on a disabled default seat via a temporary principal grant and table configure. Active leases block delegation. Existing enabled policies, orders and overrides remain in force. Normal shutdown and failed startup close relays and direct children and restore changed policies before releasing the store. Synced game writes, including creation, survive launch failure. Forced process death may leave temporary files or changed policy. Recovery still needs new grants.
- Uncertified titles are for isolated tests or explicit cooperative demos only. Keep the executable in its installed catalog layout. Status shows relay state only. No private view, relay address, grant ID or raw failure appears in the operator transcript.

For a local foreground harness already installed at `C:\Tools\seat.exe`, the following PowerShell command assigns DEMO to one agent.

```powershell
.\bin\bge.exe operator --store $store -m m2 --game DEMO --agent A --launcher 'C:\Tools\seat.exe' --ttl 15m
```

## Local checks

Run at the repository root with `GOMAXPROCS=4`. These checks require no external session, account, service or installed harness.

```sh
go test -count=1 ./cmd/bge/console
go vet ./cmd/bge/console
go test -count=1 -run 'TestPrincipalRestart|TestDelegateFinishAndHandback|TestMixedRosterRollback' ./cmd/bge/console
```

The tests use disposable stores and a local copy of the Go test executable as a foreground stand-in. They exercise principal and delegate DEMO finishes, handback, stale and crossed bindings, a mixed seven-seat WR lab roster, failure during launch and output, lock contention, cancellation, expiry and restart. The CLI routing and independent acceptance belong to L2.
