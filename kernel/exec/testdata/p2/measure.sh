#!/usr/bin/env bash
# Test overlays only. Run once per checkout to include the corresponding
# binder, generator and publication code. P2's old economy pins predate P3.
set -eu
export GOMAXPROCS=2
kit=$PWD/engine/kernel/exec/testdata/p2
bash "$kit/imperium.sh" env
d=${BGE_OUT:?}/measure
mkdir -p "$d"
# Reuse the stage 0 host fixture, selecting the last decision as well.
sed -e 's/op == "later" {/op == "later" || op == "tail" {/' \
    -e 's/case "commit", "preview":/case "commit", "preview", "tail":/' \
    -e '/^func BenchmarkStage/,$d' tools/corev1/canon/testdata/profile_test.go > "$d/stage_test.go"
cat >> "$d/stage_test.go" <<'EOF'
func BenchmarkPositions(b *testing.B){
    for _,title:=range []string{"dune","his"} {
        for _,op:=range []string{"commit","tail"} {
            b.Run(title+"/"+op,func(b *testing.B) {
                c:=profileSetup(b,title,op)
                exec.P2Benchmark(b,func(){stageCall(&c)})
                b.ReportMetric(float64(c.depth),"decisions")
            })
        }
    }
}
EOF
pkg=engine/kernel/exec
for pin in "${@:-HEAD}"; do
  git rev-parse "$pin"
  dest=$d/$pin
  mkdir -p "$dest"
  sed '/p2_imperium_test.go/,$d' "$BGE_OUT/subject/overlay.json" > "$dest/overlay.json"
  {
    echo "\"$PWD/$pkg/p2_imperium_test.go\":\"$kit/imperium_test.go\","
    echo "\"$PWD/$pkg/p2_bench_test.go\":\"$kit/commit_test.go\","
    echo "\"$PWD/engine/unstable/host/p2_stage_test.go\":\"$d/stage_test.go\","
    for src in engine candidate envelope projection recovery; do
      git show "$pin:$pkg/$src.go" | sed \
        -e '/s, err := e.game.Decode/i\    decP2++' \
        -e '/b, err := e.game.Encode/i\    encP2++' \
        -e '/c.snapshot = c.save(c.state)/a\    if sampling { recordP3(c.head.State, c.snapshot) }' \
        -e '/c\.inspect(.*(.*))/i\    end := sampleP2(0)' \
        -e '/c\.inspect(.*(.*))/a\    end()' \
        -e '/^func detached(r wire.Response) wire.Response {/a\    defer sampleP2(1)()' > "$dest/$src.go"
      echo "\"$PWD/$pkg/$src.go\":\"$dest/$src.go\","
    done
    echo "\"$PWD/$pkg/meter.go\":\"$kit/meter.go\"}}"
  } >> "$dest/overlay.json"
  opts=(-p 2 -overlay "$dest/overlay.json" -tags bge_test)
  GOWORK=$BGE_OUT/subject/go.work go test "${opts[@]}" -c -o "$dest/bench" ./engine/kernel/exec
  # The root module supplies private imports. No Imperium import in host.
  GOWORK=off go test "${opts[@]}" -c -o "$dest/positions" bge.invalid/engine/unstable/host
  for bin in bench positions; do
    "$dest/$bin" -test.run '^$' -test.bench '^Benchmark(P2|Positions)$' -test.benchtime "${REPS:-20}x" -test.count "${COUNT:-3}" -test.benchmem > "$dest/$bin.log" || { cat "$dest/$bin.log"; exit 1; }
    grep '^Benchmark' "$dest/$bin.log"
  done
done
