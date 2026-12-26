package paired

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
)

// One scheduler allocation covers both windows. Only the job directories
// and file transport are simulated. No queue submission or SSH hop here.
func TestAdmittedInterruption(t *testing.T) {
	if os.Getenv("BGE_TEST_ADMITTED") != "1" {
		t.Skip("requires a disposable unprivileged two-core job")
	}
	job := filepath.Dir(os.Getenv("BGE_OUT"))
	cpus := affinity()
	if os.Geteuid() == 0 || os.Getenv("GOMAXPROCS") != "2" || strings.Count(cpus, ",") != 1 ||
		string(bridge.Small(join(job, "cpus"))) != cpus+"\n" {
		t.Fatal("expected two assigned CPUs and an unprivileged worker")
	}
	p := partsFixture(t)
	m := example(t, 3, 3)
	root := join(p.root, "native")
	must(t, bridge.MakePrivate(root))
	m.Linux.Runner = join(root, "gaterun")
	must(t, exec.Command("go", "build", "-p", "2", "-o", m.Linux.Runner, "./cmd/queueworker").Run())
	m.Linux.Worker = bridge.ArchiveHash(m.Linux.Runner)
	// Hold the first synthetic unit until the native stop file appears.
	// A bound prevents a broken controller from stranding a test process.
	exe, err := os.Executable()
	must(t, err)
	if !safeRoot.MatchString(exe) || !safeRoot.MatchString(root) {
		t.Fatal("unsafe fixture path")
	}
	m.Linux.Executable = join(root, "unit")
	script := `#!/bin/sh
set -eu
if [ "$5" = 0 ]; then
  mkdir "` + root + `/entered"
  n=0
  while [ ! -f "$GATERUN_STOP" ]; do
    n=$((n+1))
    [ "$n" -lt 400 ] || exit 1
    sleep .05
  done
fi
exec "` + exe + `" "$@"
`
	must(t, os.WriteFile(m.Linux.Executable, []byte(script), 0700))
	m.Linux.Binary = bridge.Sum([]byte(script))
	t.Setenv("BGE_PEER_PARENT", "")
	path := join(root, "run")
	window := func(l launch, stop bool) Snapshot {
		t.Helper()
		out := join(join(p.root, jobName(m, l)), "out")
		must(t, os.MkdirAll(out, 0700))
		t.Setenv("BGE_OUT", out)
		var log bytes.Buffer
		done := make(chan error, 1)
		go func() { defer close(done); done <- admit(m, bytesOf(l), &log) }()
		defer func() { <-done }() // also join on a failed assertion before cleaning scratch
		if stop {
			var pulse peerPulse
			for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				if bridge.Private(join(root, "entered")) && bridge.Canonical(bridge.Small(join(out, "pulse")), &pulse) {
					break
				}
			}
			if pulse.First.State.Status != run.Running || pulse.Binding != binding(m, l) || pulse.CPUs != cpus {
				t.Fatal("no live admission")
			}
			_, err := freeze(path, io.Discard)
			deny(t, err)
			must(t, os.Mkdir(join(out, "stop-"+hash(pulse.First)), 0700))
		}
		must(t, <-done)
		var final peerPulse
		must(t, load(join(out, "pulse"), &final))
		snap, err := freeze(path, io.Discard)
		must(t, err)
		if log.String() != hash(final)+"\n" || final.Binding != binding(m, l) || final.CPUs != cpus ||
			final.StopAcknowledged != stop || !final.Now.State.Closed || final.Now != snap.Native ||
			!continuity(final.First, final.Now, l.From, l.Limit) {
			t.Fatal("unverified admission closure")
		}
		return snap
	}
	prev := window(launch{m.Job, 0, 3, Snapshot{}}, true)
	if prev.Native.State.Status != run.Stopped || prev.Native.State.Completed != 1 {
		t.Fatal("wrong boundary")
	}
	next := launch{nonce(), 1, 3, prev}
	final := window(next, false)
	if final.Native.State.Status != run.Done || final.Native.State.Completed != 3 || final.Native.Token == prev.Native.Token {
		t.Fatal("resume failed")
	}
	var size byteCount
	got, err := freeze(path, &size)
	must(t, err)
	if got != final {
		t.Fatal("closure changed")
	}
	must(t, exportParts(path, p.out, final))
	p.m, p.queue = m, true
	p.ret = Return{Attempt: next.Attempt, Manifest: hash(m), Linux: final}
	p.drop = partName(0)
	deny(t, p.fetch(int64(size), partSize))
	p.drop = ""
	must(t, p.fetch(int64(size), partSize))
	if p.starts != 1 || p.requests["index"] != 1 || p.requests[partName(0)] != 2 {
		t.Fatal("unexpected redispatch")
	}
	_, err = inspect(m, m.Linux, []Snapshot{prev, final}, join(p.root, "peer/out/run.tar"), io.Discard)
	must(t, err)
	t.Log("two assigned CPUs, closed at 1, resumed to 3, one export, verified retry and both seals")
}
