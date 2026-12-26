# Paired host measurements

Only disposable synthetic matches belong here. Use the same Go release, target,
build tags, installation data, benchmark source and GOMAXPROCS on both sides.
The self-comparison below exercises the command protocol. For a comparison
replace the second executable and pin. The supplied `DEMO` has one legal
decision, so measure it at depth zero. Longer runs need a different recipe
or an explicitly labelled episode composition.

From the engine module on a benchmark host, with an empty private output directory:

```sh
export GOMAXPROCS=4
lab=$(mktemp -d)
go build -tags bge_test -o "$lab/bgebench" ./bench/cmd/bgebench
b=$lab/bgebench
pin=$(git rev-parse HEAD)
"$b" -prepare "$lab/demo" -title demo -depth 0
BGE_OUT="$lab/out" "$b" -fixture "$lab/demo" -base "$b" -next "$b" \
    -base-pin "$pin" -next-pin "$pin" -n 20 -absent 20
go test -tags bge_test -count=1 -bench . -benchmem ./bench
```

Register private titles in the composing module with `bench.Main`. Supply
a lazy catalog of factories and named recipes. A recipe submits one new
then N legal commits through a bound principal and returns the next
unsubmitted commit. Use live bases from History.Choice. The seed is 32
bytes of value 1. A recipe can add a named expansion with a prefix.
The driver expects direct histories with no rejected or duplicate writes.
Preparation requests an ordinary checkpoint one record before the head
(or at creation for depth zero). Production cadence still applies.
Use `-head` to request a head checkpoint. Derived files are private.

The controller clones the input outside timing. Each write gets the
same pre-append bytes, with a flushed reset checked against the original
journal digest. The controller resets derived files between samples.
Open/restore/replay
and sync counters from the tagged observer are checked after close.
An unexpected code, drift from the first reply including LF, warm-up
drift, or missing cache evidence invalidates the series. Discard a failed
run on any mismatch. Only resume interrupted work with the original
trusted inputs. `-resume` checks complete CSV cells and recomputes partial
ones from scratch. Use `-op` for disjoint operation shards and `-cold-only`
for the two cold modes. Never pool fixtures or worker configurations.

For shutdown comparisons, use a separate output tree for each option
set. With `-clean-next`, an untimed view opens and closes the candidate
on the actual clone. Its timed recovery must hit the head, verify all
bytes, replay zero lines and perform zero open syncs. A candidate write
still needs one append sync. The absent path always starts with the
journal alone. The driver also compares complete post-append file
digests. `-deep` limits server measurements to persistent commits.
On Linux amd64, `-ram` keeps the clone in /dev/shm with the journal
on a controller-owned memfd for containers with small tmpfs mounts.
The profile mode builds a throwaway 5,000-decision store there, tagging
the final 500 real commits for pprof. Never reuse a profile fixture.

* Service starts in the handler after request parsing and ends on entry
  to the socket Write. A priming view opens recovery before timing.
* Persistent times transport.Client.Call including codec and response
  validation on that same bound connection.
* Warm CLI forks this executable for its v1 JSON stdin path using the
  engine parser, RoundTrip and writer. Includes new connection, excludes
  server startup. The cli-service row is its own matched server interval.
* Cold starts the same binary in single-call host mode with no listener.
  Each invocation opens a new authority, provisions a private seat, and
  recovers from the store. The absent path contains only the journal.
  Process timers run from just before Start through the reply LF and
  exclude Wait and teardown. File-system caches can be warm.

Raw nanoseconds include pairs in alternating AB/BA order. Statistics
are nearest rank. The allocation gate measures repeated Engine.Prepare
on a fixed prompt without publishing. It gates object count and allocated
bytes independently at 110% of the committed baseline. No clock is gated.

## Private depth allocation gate

From the composing repository root on Linux amd64 with Go 1.25 run

```sh
bash bench/perf/alloc.sh
```

This builds the test in the installed bin layout with the existing
episode overlay and four Go processors. Each private recipe publishes
5,000 legal decisions in memory. The next commit must be a fresh,
publishable success at sequence 5,002 every time. Only Engine.Prepare
is metered. The test independently allows up to 110% of the objects
and bytes in bench/perf/allocation_test.go. No latency threshold applies.
It needs the private catalog, title data and profile input tapes, but
no prepared store or network. The public module stays self-contained.

## Serial diagnostics

The composing repository's bench/perf/windows.ps1 builds the composition
overlay, then bench/perf/overlay adds serial probes. Use a fresh output
directory outside the checkout. Pass -Inputs pointing at the parent of
demo5000, his5000 and dune5000. Never run parallel clients with this
instrumentation. The Windows performance counter resolves calls shorter
than one interrupt-clock tick. The controller requires a successful
Wait on each child before publishing its PID in the row. A second PID
is the nested one-shot client.

* In matrix rows ns ends at LF or persistent return. service is the
  matched handler interval (zero for cold). Warm recovery and marker
  reads belong to the prime. Cold recovery includes markerRead.
  markerSave is after the reply. An absent row is a single journal-only
  commit. A reply digest links that call to the corresponding matrix.
* A stream row times handler entry through canonical response framing.
  The live-prompt lookup and grant are outside the timer. depth is the
  starting decision count. seq includes creation and the current call.
  The first row carries recovery and the last carries marker save,
  both outside service. Only invalidate (clearing the in-memory hint)
  is on the commit path. appendOther excludes write, flush and invalidate.
  cacheFlush is a subset of checkpoint. All durations are nanoseconds.
* Use -persistent-only with the ordinary paired controller to isolate
  service and round trip. The private trend.sh freezes the split title
  sources so both engine revisions can reopen the same pinned journals.
