# Standalone checks

Run from the module root on Windows and POSIX with a matching Go toolchain. Set `$env:GOWORK = 'off'` in PowerShell or `export GOWORK=off` in a POSIX shell. Use disposable storage for tagged builds.

```text
go vet ./docs/guess ./examples/demo ./game ./gametest
go test -count=1 ./docs/guess ./examples/demo ./game ./gametest
go test -count=1 -tags bge_test ./docs/guess ./examples/demo ./game ./gametest
go run -tags bge_test ./cmd/bge gate fast --game DEMO --source examples/demo --seeds 1
```

Require zero exit on each line. The first three check the author packages and examples. The last checks a single seed with source import inspection. Save any evidence privately. For changes elsewhere also test the affected packages.

A capture alone can close successfully with a negative verdict. See [how to judge a bundle](../gate/README.md). DEMO has no hidden alternatives. GUESS tests a specific disclosure rule and has no registered privacy markers. Neither example certifies another title. Separate platform runs cannot establish cross-platform replay equality. That needs a [paired comparison](../gate/paired/README.md).

## Complete source check

Use a fresh copy of the module. Set `GOWORK=off`, `GOTOOLCHAIN=local`, `GOPROXY=off` and `GOMAXPROCS=4` in the environment. Leave live remote tests disabled. The [source inventory](../THIRD_PARTY.md) lists tools used outside Go.

```text
go list -m all
go build -buildvcs=false ./...
go test -count=1 -buildvcs=false ./...
go build -buildvcs=false -tags bge_test ./...
go test -count=1 -buildvcs=false -tags bge_test ./...
```

Expect just the module named in [go.mod](../go.mod) and zero exit from each command. The tagged build enables destructive crash simulations on disposable test stores. Keep production data out of the test environment.
