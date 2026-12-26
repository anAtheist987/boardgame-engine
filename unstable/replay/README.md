# Offline recorded-seat replay

Use a reviewed, synthetic single-seat recording. Run from the repository root.

```powershell
go build -o bin/bge.exe ./cmd/bge
bin/bge.exe serve --replay --help
bin/bge.exe serve --replay contracts/v1/fixtures/demo.json --listen 127.0.0.1:0
```

`replay.Run(ctx, args, out)` receives everything after `serve`. The required `--replay FILE` selects one local regular file. The optional `--listen IP:PORT` takes a numeric loopback address, default `127.0.0.1:0`. Port zero lets the OS choose. Each flag takes a separate value and may appear once in either order. Neither live endpoints nor stores are accepted. Help works locally.

The process loads and validates the entire file before binding. It prints one line containing the base URL (no trailing slash), then serves immutable bytes until cancellation. Use Ctrl+C in the CLI. The caller supplies the cancellation context. Cancellation closes the listener and active connections. Restart to load a different file. Exit 0 means help or cancellation, 5 means bad arguments or unreadable/invalid recording, and 1 means startup, output or serving failure. Errors never print paths, raw frames or diagnostics.

## HTTP

Append these exact paths to the printed URL. All successful responses are compact canon-v1 UTF-8 JSON without a trailing newline.

| Method and path | Response |
| --- | --- |
| `GET /` | Metadata with `v`, `game`, `match`, `seat`, `privacy`, `scope` and integer `frameCount` |
| `GET /fixture` | The recording object, preserving the recorded request and response fields |
| `GET /frames/N` | One object with `request` and `response`. Use a zero-based decimal index, e.g. `/frames/0` |

Only GET is available. No query strings, selectors, path normalization, redirects, UI or file browsing. The handler returns empty 404 responses for unknown targets and out-of-range indices, 405 for other methods and 403 for foreign Host, cross-site fetch or invalid Origin. Use the exact advertised host and port. If present, Origin must be the single advertised base URL. Responses disable caching and cross-origin sharing.

Loopback is accessible to other local processes. Never supply private stores, live recordings, book text, grants, credentials or seeds. Treat every label and hint as inert untrusted text. Only use `uncertified` fixtures in isolated tests or explicit co-op demos.

## Input checks

- Up to 8 MiB of UTF-8 JSON and 4,096 frames, with the wire limit of 1 MiB per request. Closed v1 names are case-sensitive. Duplicate names, invalid Unicode and extra values fail the whole load.
- The root has the six metadata fields above plus `frames` in place of `frameCount`. Privacy is `certified` or `uncertified`. Scope is `terminal` exactly when the current position ends at `now.where == ["terminal"]`, otherwise `opening`.
- Start with successful `new` and include successful `view`, `expand` and `preview` before writing. A fresh `commit`, `draft` or `undo` must match the preview for that basis. `wait` and `log` are also allowed. There must be at least one successful post-creation write.
- Each frame has exactly two fields. The v1 response determines its exit via `Response.ExitCode()`. A separate `exit` field is invalid. The server checks seat binding, projected prompts, privacy, verb, request and receipt IDs, view hashes, visible progress, repeated events and retry identity. Older retries leave the current position unchanged.
- Validation uses `kernel/wire` and `internal/transport.Matches`. Reserved input names are rejected even in open scalar maps. The server cannot certify free text, verify game legality or establish provenance. Review the recording before use.

## Component checks

```powershell
$env:GOMAXPROCS = '4'
go test -count=1 ./internal/replay
go vet ./internal/replay
```

Tests use a self-contained DESIGN section 3.6 sample and loopback HTTP.
