#!/usr/bin/env bash
# Run from checkout root. BASE is a separate, clean checkout of e9563413.
set -eu
export GOWORK=off GOMAXPROCS=4
d=${BGE_OUT:?}
case "${1:?}" in
audit)
  # Build the independently pinned checker outside the checkout.
  dir=$d/vet
  mkdir -p "$dir"
  BGE_ROOT=${BGE_ROOT:-/srv/bge}
  git --git-dir="${REPO:-$BGE_ROOT/repo.git}" archive 21ebb2f6 go.mod tools/vet tools/corev1/shims | tar -x -C "$dir"
  (cd "$dir"; go build -o "$dir/check" ./tools/vet)
  "$dir/check"
  ;;
retain)
  bash engine/kernel/exec/testdata/p2/imperium.sh env
  cd engine
  export GOWORK=$d/subject/go.work
  go test -p 2 -count=1 -v -timeout 10m -overlay "$d/subject/overlay.json" -run '^TestP2Imperium$' ./kernel/exec -args -p2.first 4 -p2.games 1 -p2.retain
  ;;
walk)
  cd engine
  go test -p 4 -c -o "$d/paired" ./kernel/exec
  (cd kernel/exec
    for block in {0..9}; do
      test ! -f "$d/$block.done" || continue
      "$d/paired" -test.v -test.run '^TestImmutableWalk$' -p2.first $((block*200)) -p2.games 200 > "$d/$block.log" || { cat "$d/$block.log"; exit 1; }
      touch "$d/$block.done"
      tail -3 "$d/$block.log"
    done)
  go test -count=1 -v -run '^TestDemoImmutable$' ./examples/demo -args -p2.demo 2000
  go test -count=1 -race -tags bge_test -run '^Test(Immutable|ProviderBufferIsolation|StateImports|RepeatedRead|CommitSnapshots|Private.*Fault)' ./kernel/exec ./gate/cli
  go test -count=1 -v -run '^Test(Proof|SnapshotAliases)$' ./toolkit/im
  go test -count=1 -v -short -run '^TestImmutableWalk$' ./kernel/exec
  ;;
suites)
  for tag in default bge_test; do
    for m in engine . tools/corev1/extmod; do
      (cd "$m"
       name=$(basename "$m"); if test "$m" = .; then name=root; fi
       go test -p 5 -timeout 35m -tags="${tag#default}" -count=1 -json ./... > "$d/$name-$tag" || echo "$name $tag red")
    done
  done
  ;;
hosts)
  export SPLIT_BASE=${BASE:?} INT2_TMP=/dev/shm
  go test -p 4 -count=1 -v -timeout 35m -tags=bge_test,split_gate ./tools/corev1/binary ./tools/corev1/journal
  ;;
engine)
  cd engine
  go run ./internal/tools/canongen -out "$d/generated.go"
  cmp "$d/generated.go" kernel/wire/canon_generated.go
  for tag in default bge_test; do
    go vet -p 4 -tags="${tag#default}" ./kernel/exec ./kernel/wire ./toolkit/im ./game ./examples/demo
    # Keep runner stores on tmpfs, as in the split matrix.
    packages=$(go list -tags="${tag#default}" ./...)
    go test -p 4 -count=1 -tags="${tag#default}" -timeout 30m -json $(grep -v '/gate/run$' <<< "$packages") > "$d/engine-$tag"
    go test -count=1 -exec 'env TMPDIR=/dev/shm' -tags="${tag#default}" -json ./gate/run > "$d/run-$tag" || echo "runner $tag red"
    echo "engine $tag done"
  done
  ;;
*) exit 2;;
esac
