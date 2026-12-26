# Board game engine

A Go host runs the rules and keeps a private journal. Every player or program gets a seat, a view of that seat and a menu of legal choices. A preview shows what can be known before commitment. A successful move returns a receipt.

Start in the directory containing [go.mod](go.mod) with Go 1.24 or newer. The module name `bge.invalid/engine` works locally. No download or account is needed with a matching Go toolchain.

| Goal | Run from this directory |
| --- | --- |
| See two seats play through a restart | `go test -count=1 -v ./docs/guess` |
| Build your own game outside this module | [First game](docs/FIRST_GAME.md) |
| Find a rules callback or debug a fault | `go doc ./game.Spec` and [Go guide](docs/API.md) |
| Host an external provider and test hidden information | [Host integration and tagged probes](provider/PROTOCOL.md) |
| Ask for an exact rule | `go run ./cmd/bge rule DEMO DEMO:rules#1` |
| Drive a seat, handle a lost reply | [v1 requests and retry](docs/WIRE.md) |
| Check the bundled game | `go run -tags bge_test ./cmd/bge gate fast --game DEMO --source examples/demo --seeds 1` |

Fast writes private evidence. The test tag enables crash recovery checks. Use disposable stores. DEMO has no hidden partitions. Its privacy result is not applicable. See [gate results](gate/README.md) before interpreting an exit code.

## Play one move

Use an unbound terminal with no `.bge-seat` file and no `BGE_ENDPOINT`, `BGE_MATCH` or `BGE_SEAT` environment variables. Choose one block.

**Windows PowerShell**

```powershell
$env:GOWORK = 'off'
$dir = Join-Path $env:TEMP ([guid]::NewGuid().ToString())
go build -o "$dir/bin/bge.exe" ./cmd/bge
& "$dir/bin/bge.exe" operator --store "$dir/store" -m m1 --game DEMO --human A
```

**POSIX shell**

```sh
export GOWORK=off
dir=$(mktemp -d)
go build -o "$dir/bin/bge" ./cmd/bge
"$dir/bin/bge" operator --store "$dir/store" -m m1 --game DEMO --human A
```

Keep the operator running. Paste its entire private play command into a second fresh terminal on the same machine. It enters the directory that grants access to A. Enter `1` to preview Finish and `y` to commit. Look for game over. To see the revision 2 receipt as well, insert ` --details` immediately after `-s A` in the printed command before running it. Type `stop` at the operator. Keep the store outside version control.

[Trust and reporting](SECURITY.md) · [Contributing](CONTRIBUTING.md) · [Local CI](ci/README.md) · [External provider protocol](provider/PROTOCOL.md)

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
