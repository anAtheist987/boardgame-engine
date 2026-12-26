package paired

import (
	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
	"io"
	"os"
	"testing"
	"time"
)

func nativeWorker(t *testing.T, m *Manifest) string {
	t.Helper()
	root := join(t.TempDir(), "native")
	must(t, bridge.MakePrivate(root))
	exe, err := os.Executable()
	must(t, err)
	m.Linux.Runner = join(root, "worker")
	m.Linux.Executable = exe
	b, err := os.ReadFile(exe)
	must(t, err)
	must(t, os.WriteFile(m.Linux.Runner, b, 0700))
	m.Linux.Worker = bridge.Sum(b)
	m.Linux.Binary = m.Linux.Worker
	return root
}

func TestStartExactID(t *testing.T) {
	for _, id := range []string{"relay", "ReLay:1"} {
		m := prepareSynthetic(t, id)
		path := join(nativeWorker(t, &m), "run")
		l := launch{m.Job, 0, 1, Snapshot{}}
		m.Scope[0].ID = "RELAY"
		_, err := start(path, m, m.Linux, l)
		deny(t, err)
		m.Scope[0].ID = id
		ack, err := start(path, m, m.Linux, l)
		must(t, err)
		deadline := time.Now().Add(30 * time.Second)
		for !ack.State.Closed && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
			ack, err = run.Observe(path, nil)
			must(t, err)
		}
		if !ack.State.Closed || ack.State.Status != run.Done || ack.State.Completed != 1 {
			t.Fatal(id, ack.State)
		}
	}
}

func TestNativeHistory(t *testing.T) {
	m := example(t, 2, 1)
	root := nativeWorker(t, &m)
	path := join(root, "run")
	var hist []Snapshot
	var prev Snapshot
	id := m.Job
	_, err := start(path, m, m.Linux, launch{id, 0, 2, prev})
	deny(t, err)
	if !bridge.Absent(path) {
		t.Fatal("worker started past the barrier")
	}
	for i := 0; i < 2; i++ {
		ack, err := start(path, m, m.Linux, launch{id, i, i + 1, prev})
		must(t, err)
		deadline := time.Now().Add(30 * time.Second)
		for !ack.State.Closed && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
			ack, err = run.Observe(path, nil)
			must(t, err)
		}
		snap, err := freeze(path, io.Discard)
		must(t, err)
		if !snap.Native.State.Closed || snap.Native.State.Completed != i+1 {
			t.Fatal("unclosed prefix")
		}
		hist = append(hist, snap)
		target := join(root, number(i))
		must(t, os.Mkdir(target, 0700))
		must(t, export(path, target, snap))
		archive := join(target, "run.tar")
		_, err = inspect(m, m.Linux, hist, archive, io.Discard)
		must(t, err)
		if i == 1 {
			hist[0].Native.Birth = "stale"
			_, err = inspect(m, m.Linux, hist, archive, io.Discard)
			deny(t, err)
		}
		prev = snap
		id = nonce()
	}
	must(t, os.Remove(join(path, generation+"00000000.unit")))
	_, err = freeze(path, io.Discard)
	deny(t, err)
}
