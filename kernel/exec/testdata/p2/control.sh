#!/usr/bin/env bash
# BASE and IMP refer to the detached base checkout and title module.
set -eu
export GOMAXPROCS=2
base=$(git -C "${BASE:?}" rev-parse --short=8 HEAD)
test "$base" = e9563413 || test "$base" = f477c1d6
subject=$(git -C "${IMP:?}" rev-parse HEAD)
case "$subject" in
    2d41adaef6045e7bbbbd0a156434e6e911a34ebd|2cbeef033887d76f856916f9b7b17c5f99d5b766) ;;
    *) echo "unexpected title pin"; exit 1;;
esac
kit=$PWD/engine/kernel/exec/testdata/p2
out=${BGE_OUT:?}/control
for pin in "$BASE" "$PWD"; do
    d=$out/$(git -C "$pin" rev-parse --short=8 HEAD)
    mkdir -p "$d"
    if [ ! -f "$d/go.work" ]; then (cd "$d"; GOWORK=off go work init "$pin/engine" "$IMP"); fi
    export GOWORK=$d/go.work
    printf '{"Replace":{"%s/engine/kernel/exec/control_p2_test.go":"%s/control_test.go"}}' "$pin" "$kit" > "$d/overlay.json"
    if [ ! -x "$d/play" ]; then (cd "$pin/engine"; go test -p 2 -c -overlay "$d/overlay.json" -o "$d/play" ./kernel/exec); fi
    for n in "$@"; do
        test ! -f "$d/$n.done" || continue
        "$d/play" -test.run '^TestP2Control$' -p2.control "$n" > "$d/$n.log"
        grep '^control ' "$d/$n.log" > "$d/$n.done"
        cat "$d/$n.done"
        if [[ $subject == 2cbeef03* ]]; then grep -q ' stop terminal ' "$d/$n.done"; fi
    done
done
for n in "$@"; do cmp "$out/$base/$n.done" "$d/$n.done"; done
