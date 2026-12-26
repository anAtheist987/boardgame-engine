# Private table snapshots

Under the exclusive match lock, pass an existing, private, per-match directory
to `tablestore.Open`. Keep the lock across recovery and all table operations.

```go
store, err := tablestore.Open(matchDir)
if err != nil {
    return err
}
cfg.Store = store // table.Config
service, err := table.Open(cfg)
```

Open checks the directory. Load verifies the snapshot and returns detached
bytes. SaveSync accepts a complete nonempty byte slice and checks the old
snapshot before overwriting it. Both operations cost linear time and memory.
No handle needs closing. On error suspend the table and recover under lock
with a fresh store and service. The host supplies recovery uncertainty to
the service. Only the service defines the payload and retires grants.
Never serialize live grants or use the rules journal for this state.

## Publication and recovery

* The only current file is `table/snapshot` under the match directory.
  Its format is the eight ASCII bytes `BGETBL01`, the 32-byte SHA-256 of
  the payload and the payload itself. Invalid or missing current files
  fail closed. Errors contain no paths, OS diagnostics or snapshot bytes.
* On first save, publish the directory together with its complete file.
  An absent `table` directory at first use means empty. Once present it
  marks initialization, so a missing file inside it remains an error across
  restarts. Never promote abandoned `.table-*` or `.snapshot-*` staging
  entries. They can contain private data after a crash.
* Sync and close each staged file before replacing the current name.
  Linux uses sibling rename and parent directory fsync. Windows uses
  same-volume MoveFileExW with replace-existing and write-through.
  Failures before replacement preserve the prior snapshot. A publication
  error can leave either version current and disables that Store instance.
  Recovery reads only the installed version.

Use a trusted, durably created directory on a local filesystem supporting
atomic rename and flush. Unix staging modes are 0700 for directories and
0600 for files. Windows inherits the host's private ACLs. The checksum
detects accidental damage. It provides no authentication, encryption or
rollback protection. After reopening, deletion of the entire table
directory is indistinguishable from first use. Protect the directory and
restore it with the match. There is no transaction with game storage.

Run `go test -count=1 ./internal/host/tablestore` and
`go vet ./internal/host/tablestore` from the repository root.
