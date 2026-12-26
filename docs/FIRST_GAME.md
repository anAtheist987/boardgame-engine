# Build a two-seat game

**GUESS:rules#1** A secretly chooses Moon or Sun. B guesses once. A hit wins for B, a miss wins for A. Both learn the result. Cite this paragraph for the example, which has no installed book. In [rules.go](guess/rules.go), the pick has no recipients. The guess names both seats in `Seen` and returns only the result in `Show`.

Start in the engine module with Go 1.24+ and a fresh, unbound shell. Pick one block to copy GUESS into a temporary module, test it and start the operator.

### Windows PowerShell

```powershell
$env:GOWORK = 'off'
$engine = (Get-Location).Path
$dir = Join-Path $env:TEMP ([guid]::NewGuid().ToString())
New-Item -ItemType Directory -Path $dir | Out-Null
Copy-Item ./docs/guess/* -Destination $dir
Set-Location -LiteralPath $dir
go mod init example.org/guess
go mod edit "-go=1.24.0" "-require=bge.invalid/engine@v0.0.0" "-replace=bge.invalid/engine=$engine"
go test -count=1 .
go build -o bge.exe .
.\bge.exe operator --store ./store -m duel --game GUESS --config config.json --human A --human B
```

### POSIX shell

```sh
export GOWORK=off
engine=$(pwd)
dir=$(mktemp -d)
cp ./docs/guess/* "$dir/"
cd "$dir"
go mod init example.org/guess
go mod edit "-go=1.24.0" "-require=bge.invalid/engine@v0.0.0" "-replace=bge.invalid/engine=$engine"
go test -count=1 .
go build -o bge .
./bge operator --store ./store -m duel --game GUESS --config config.json --human A --human B
```

The [config](guess/config.json) is UTF-8 without a BOM, exactly `{"scenario":"duel","seats":["A","B"],"variants":{}}`. Only single-seat DEMO can omit `--config`. Assign every seat once. Keep the store private.

Leave the operator running. In fresh terminals use A's printed command first, then B's after A commits. Add ` --details` just after `-s A` or `-s B` for technical output. Each enters `1` then `y` for Moon. A's preview stops at `other-seat`, B's at `hidden`. Before guessing, B's log contains only `created` and `changed` notices with empty fields (`BGE:wire#control`). Afterward both see `hit`. Use `d` for details and `q` to leave. Type `stop` at the operator. Repeat its command with the same store to resume.

### Change one rule

Add Star in the copied module after stopping the operator. Keep both [preview boundaries](API.md).

1. In [rules.go](guess/rules.go), add `|| mark == "star"` to `valid` and append `{ID: "star", Label: "Star"}` to the choices in `next`. Add `"star"` to the panel's `OneOf` in [main.go](guess/main.go).
2. `Expand` sorts by ID. Set `duelMarks` in [rules_test.go](guess/rules_test.go) to `[]string{"moon", "star", "sun"}`. The test plays all nine pairs and compares B's visible history across secret picks. Keep `"comet"` illegal for the rejection test.
3. In `main.go`, change `guess-v1` to `guess-v2` in `factory` (`GameBuild`) and `rules-v1` to `rules-v2` in `bind` (`ProviderBuild`). In [deal_test.go](guess/deal_test.go), the separate random variant draws from `dealMarks`. Append `"star"` there and change `deal-test-v1` to `deal-test-v2`.
4. Repeat the test, build and operator commands using a fresh `--store ./store-v2`. Choose `2` for Star on both seats for a hit, or Star then Moon for a miss.
