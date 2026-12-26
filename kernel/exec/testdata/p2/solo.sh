#!/usr/bin/env bash
# Supplement the rotating multiplayer setups with the complete solo cohort.
# Persist one transcript digest per seed. Resume only at the same pin.
set -eu
export GOMAXPROCS=2
kit=$PWD/engine/kernel/exec/testdata/p2
bash "$kit/imperium.sh" env
export out=$BGE_OUT/subject
export GOWORK=$out/go.work
cd engine
go test -p 2 -c -overlay "$out/overlay.json" -o "$out/play" ./kernel/exec
cd kernel/exec
export GOMAXPROCS=1
seq 0 1999 | xargs -P "${WIDTH:-10}" -n 1 bash -c '
    seed=$((4*$1+3))
    if [ ! -e "$out/$seed.done" ]; then
        "$out/play" -test.v -test.run "^TestP2Imperium$" -p2.first "$seed" -p2.games 1 > "$out/$seed.log" 2>&1 || { tail -6 "$out/$seed.log"; exit 1; }
        touch "$out/$seed.done"
        if (( ($1+1)%100 == 0 )); then echo "finished seed $seed"; fi
    fi' _
echo "terminal games $(find "$out" -name '*.done' | wc -l)"
