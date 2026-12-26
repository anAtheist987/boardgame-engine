//go:build linux && bge_test

package paired

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
	"bge.invalid/engine/gate/stream"
	"bge.invalid/engine/gate/trace"
	"bge.invalid/engine/gate/trace/journal"
)

// Exercise the native barrier under the whole 10,000-input plan with a
// disposable Linux worker. No physical Windows worker or live game.
func TestCertifyNativeBarrier(t *testing.T) {
	m := certManifest(t)
	root := nativeWorker(t, &m)
	path := join(root, "run")
	_, err := start(path, m, m.Linux, launch{m.Job, 0, CertifyCount, Snapshot{}})
	deny(t, err)
	if !bridge.Absent(path) {
		t.Fatal("crossed barrier")
	}
	ack, err := start(path, m, m.Linux, launch{m.Job, 0, barrier, Snapshot{}})
	must(t, err)
	deadline := time.Now().Add(90 * time.Second)
	for !ack.State.Closed && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		ack, err = run.Observe(path, nil)
		must(t, err)
	}
	if !ack.State.Closed || ack.State.Completed != barrier || ack.State.Status != run.Stopped {
		t.Fatal(ack.State)
	}
	snap, err := freeze(path, io.Discard)
	must(t, err)
	dir := join(root, "return")
	must(t, os.Mkdir(dir, 0700))
	must(t, export(path, dir, snap))
	var proofs []string
	archive := join(dir, "run.tar")
	manifest, err := inspectUnits(m, m.Linux, []Snapshot{snap}, archive, io.Discard, &proofs)
	must(t, err)
	if len(proofs) != barrier || len(manifest) > 0 {
		t.Fatal("prefix credited as complete")
	}
	bad := snap
	bad.Native.Seal.Chain = nonce()
	_, err = inspect(m, m.Linux, []Snapshot{bad}, archive, io.Discard)
	deny(t, err)
	bad = snap
	bad.Native.State.Status = run.Failed
	_, err = inspect(m, m.Linux, []Snapshot{bad}, archive, io.Discard)
	deny(t, err)
	must(t, os.Truncate(join(path, generation+"00000000.unit"), 1))
	_, err = start(path, m, m.Linux, launch{nonce(), barrier, CertifyCount, snap})
	deny(t, err)
}

// Generate one synthetic corpus on Linux, then feed it through both OS
// framings and the complete comparator. This never provides OS evidence.
func TestCertifyScale(t *testing.T) {
	if os.Getenv("BGE_CERTIFY_SCALE") != "1" {
		t.Skip("opt-in synthetic 10000-unit comparison")
	}
	m := certManifest(t)
	root := t.TempDir()
	c := controller{root: root, m: m}
	var writers [2]*trace.Writer
	var manifests [2]stream.Manifest
	var files [2]*os.File
	sides := [2]*side{&c.w, &c.l}
	for i, n := range []Native{m.Windows, m.Linux} {
		side := sides[i]
		side.stream, side.manifest = join(root, n.OS+".stream"), join(root, n.OS+".json")
		var err error
		files[i], err = os.OpenFile(side.stream, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		must(t, err)
		writers[i], manifests[i], err = openStream(m, n, files[i])
		must(t, err)
	}
	a := adapter()
	for i, s := range m.Plan.Seeds {
		var buf bytes.Buffer
		must(t, walk(a, i, s, &buf, &m.Plan.Checks[s.Setup]))
		var sample stream.Terminal
		b, err := journal.Unpack(buf.Bytes(), &sample)
		must(t, err)
		segment, _, err := m.unpackAudit(i, b)
		must(t, err)
		for j, w := range writers {
			must(t, w.ResumeUnit(segment))
			must(t, w.CheckTerminal(bytesOf(sample)))
			manifests[j].Samples = append(manifests[j].Samples, sample)
		}
	}
	for i, w := range writers {
		raw := append(bytesOf(manifests[i]), '\n')
		must(t, w.Close(raw))
		must(t, files[i].Close())
		must(t, bridge.WriteNew(sides[i].manifest, raw))
		sides[i].history = []Snapshot{{Native: run.Observation{State: run.State{Status: run.Done, Closed: true, Completed: CertifyCount}}}}
	}
	var out bytes.Buffer
	must(t, c.report(&out))
	if !strings.Contains(out.String(), "comparison matched seeds=10000") {
		t.Fatal("missing comparison")
	}
	t.Log(strings.Split(out.String(), "reference ")[1])
	must(t, os.Truncate(c.w.stream, 100))
	deny(t, c.report(io.Discard))
}
