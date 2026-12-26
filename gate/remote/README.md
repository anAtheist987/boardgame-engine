# Remote gates

Run `bge remote --help` or build `./gate/remote/cmd/bgeremote` from the engine module. Both use the same flags. Set `BGE_REMOTE_CONFIG` to the absolute path of a trusted JSON file. Put flags before the subcommand. Flags override environment variables, which override file settings.

## Shared host

A queue host needs an installed adapter and a bare Git repository. Substitute your SSH alias and the adapter's actual paths in this example.

```json
{
  "host": "builder.invalid",
  "queueCommand": "/opt/build/queue",
  "repoPath": "/srv/build/repo.git",
  "runsRoot": "/srv/build/runs",
  "width": 4,
  "timeout": 600
}
```

```sh
bge remote sh -- 'nproc && echo "$GOMAXPROCS"'
bge remote gate HEAD -- go version
bge remote --width 2 start check-1 HEAD -- 'go version > "$BGE_OUT/version"'
bge remote status check-1
bge remote fetch check-1 ./returned-check-1
```

Use a fresh name for each start. Wait for `finished` before fetching to a new directory. A missing run returns 4. An unfinished fetch returns 5. If a connection drops after submission, check the printed run name before retrying. A disconnected client can leave a job running.

For a single artifact use `fetch NAME NEW_DIR --file LEAF`. It accepts
one regular file directly under `out` up to 64 MiB and returns it with
commit, exit and log (up to 64 KiB). The transfer checks queue metadata
and publishes only a complete selection.

The [paired controller](../paired/README.md#queued-linux-lifetime) uses
`pulse NAME COMMIT` on a queued host. This private operation checks
status, reads at most 8 KiB from the named job's owner-only `out/pulse`
and can request a stop via `--stop DIGEST`. It accepts no shell command.
The queue must report CPUs and heartbeat, preserve private run directories
and hold admission until all descendants have exited. The scheduler may
append its I/O and capacity report to the first control line. The client
keeps payloads and logs intact.

Use `bge gate fast --game ID --remote --out NEW_DIR` in a clean composition with a buildable `./cmd/bge`. This builds the tagged command at HEAD and returns its evidence. Set `BGE_REMOTE_WIDTH` and `BGE_REMOTE_TIMEOUT` to override the file. The job timeout includes waiting for admission. The default is 86400 seconds. A negative gate can still return evidence.

## Adapter contract

`queueCommand` (`BGE_REMOTE_QUEUE_COMMAND`, `--queue-command`) is an absolute executable path. SSH runs it with no arguments. Each call reads one JSON object from stdin through EOF. The client never retries a failed submission through direct mode.

- `{"mode":"probe","history":[...]}` returns a full matching commit ID or a blank line. The client sends missing objects to `git index-pack --stdin` in `repoPath`. No ref updates are needed.
- `{"mode":"sh","name":"job","cores":2,"timeout":60,"sha":"","command":"pwd"}` runs in the adapter's working directory. Modes `gate` and `start` supply a full commit ID and require a clean private checkout at that revision. Run the command with Bash. Assign 1–48 cores and allow 1–604800 seconds. The adapter owns CPU placement, temporary directories, Go width, checkout inputs and `BGE_OUT`.
- `sh` and `gate` stream adapter output and return the job exit, including 124 for timeout. `start` returns after admission to the queue. Reject duplicate names. Keep run data under `runsRoot/NAME`.
- `{"mode":"status","name":"job"}` returns 4 for a missing job. Otherwise print a header such as `[pool] job queued position 2, heartbeat 1 s ago`, `[pool] job running CPUs 2,3, heartbeat 1 s ago` or `[pool] job finished, exit 0`. Follow it with `commit FULL_SHA` (or `commit shell` for sh) and optional log lines. Return zero even if the job failed.
- Fetch uses SSH tar after status. Keep `out/`, `log`, `commit` and a final decimal `exit` together. Publish `exit` atomically after closing the log. The client checks the archive against status before publishing it. A composed gate checks the exact revision and foreground exit and publishes only `out/evidence/`.

## Direct host

Omit `queueCommand` and `timeout` only on a host that permits direct execution. For checkout jobs, configure `gitRemote` as a local Git remote name for `repoPath`. Supply `workRoot` for foreground gate checkouts and `runsRoot` for detached jobs and composed evidence. Direct mode uses Git refs and SSH scripts. Both modes require clean local source for commit jobs and keep shell commands separate from literal argument lists.
