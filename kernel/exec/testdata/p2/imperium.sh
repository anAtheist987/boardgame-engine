#!/usr/bin/env bash
# Run from a clean P2 checkout. IMP points to games/imperium in the
# separate pinned checkout. Only the scratch Go workspace and overlays
# go into BGE_OUT. No writes to the game module or its tests.
set -eu
export GOMAXPROCS=4
out=${BGE_OUT:?}/subject
mkdir -p "$out"
base=$PWD
kit=$base/engine/kernel/exec/testdata/p2
imp=${IMP:?}
test "$(git -C "$imp" rev-parse HEAD)" = 2d41adaef6045e7bbbbd0a156434e6e911a34ebd
if [ ! -f "$out/go.work" ]; then (cd "$out"; GOWORK=off go work init "$base/engine" "$imp"); fi
export GOWORK=$out/go.work
sed '/tx.s = ns/i\    captureP2(tx, \&e, ns)
 /tx := \&scenarioTx{s: s}/a\    captureP2(tx, nil, s)' "$imp/rules/scenario_runner_test.go" > "$out/instrumented.go"
cat > "$out/overlay.json" <<EOF
{"Replace":{
 "$imp/rules/scenario_runner_test.go":"$out/instrumented.go",
 "$imp/rules/p2_test.go":"$kit/golden_test.go",
 "$imp/play/p2.go":"$kit/subject.go",
 "$base/engine/kernel/exec/p2_imperium_test.go":"$kit/imperium_test.go"
}}
EOF
if [ "${1:-all}" = env ]; then exit 0; fi
(cd "$imp"; go test -p 3 -count=1 -timeout 25m -overlay "$out/overlay.json" -v -run '^Test(P2Goldens|Scenarios)$' ./rules) > "$out/goldens" 2>&1 & gold=$!
cd engine
go test -p 3 -c -overlay "$out/overlay.json" -o "$out/play" ./kernel/exec
cd kernel/exec
rc=0
for n in $(seq 0 "${LAST:-3}"); do
    if [ ! -e "$out/$n.done" ]; then
        if "$out/play" -test.v -test.run '^TestP2Imperium$' -p2.first "$n" -p2.games 1 > "$out/$n.log" 2>&1; then
            touch "$out/$n.done"
        else rc=1; fi
    fi
    tail -8 "$out/$n.log"
done
wait "$gold" || rc=1
tail -12 "$out/goldens"
exit "$rc"
