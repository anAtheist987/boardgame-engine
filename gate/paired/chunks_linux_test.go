package paired

import (
	"io"
	"os"
	"testing"
	"time"

	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
)

func TestChunkNative(t *testing.T) {
	p := partsFixture(t)
	m := &p.m
	path := join(nativeWorker(t, m), "run")
	p.ret.Manifest = hash(*m)
	ack, err := start(path, *m, m.Linux, launch{m.Job, 0, 1, Snapshot{}})
	must(t, err)
	deadline := time.Now().Add(30 * time.Second)
	for !ack.State.Closed && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		ack, err = run.Observe(path, nil)
		must(t, err)
	}
	measured, err := remoteNative(*m, "measure", nil)
	must(t, err)
	frozen := measured.(measurement)
	p.ret.Linux = frozen.Snapshot
	if ack.State.Status != run.Done || ack != p.ret.Linux.Native {
		t.Fatal("missing terminal")
	}
	t.Setenv("BGE_OUT", p.out)
	wrong := p.ret.Linux
	wrong.Archive = nonce()
	bad := join(p.root, "mismatch")
	must(t, os.Mkdir(bad, 0700))
	deny(t, exportParts(path, bad, wrong))
	if !bridge.Absent(join(bad, "receipt")) {
		t.Fatal("signed wrong export")
	}
	got, err := remoteNative(*m, "export", bytesOf(p.ret.Linux))
	must(t, err)
	if got != hash(p.ret.Linux) || !bridge.Absent(join(p.out, "run.tar")) {
		t.Fatal("export layout")
	}
	must(t, p.fetch(frozen.Size, partSize))
	_, err = inspect(*m, m.Linux, []Snapshot{p.ret.Linux}, join(p.root, "peer/out/run.tar"), io.Discard)
	must(t, err)
	again, err := freeze(path, io.Discard)
	must(t, err)
	if again != p.ret.Linux {
		t.Fatal("native custody changed")
	}
}

type zeroStream struct{}

func (zeroStream) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// Opt in on a disposable Linux filesystem. The synthetic tar-sized byte
// stream exercises the production part width above the whole-fetch limit.
func TestChunkGiB(t *testing.T) {
	if os.Getenv("BGE_TRANSFER_SCALE") != "1" {
		t.Skip("needs over 1 GiB of scratch")
	}
	p := partsFixture(t)
	n := p.encode(io.LimitReader(zeroStream{}, (1<<30)+512), partSize)
	p.drop = partName(12)
	deny(t, p.fetch(n, partSize))
	p.drop = ""
	must(t, p.fetch(n, partSize))
	if p.starts != 1 || p.requests[partName(11)] != 1 || p.requests[partName(12)] != 2 {
		t.Fatal("resume")
	}
	var wire int64
	entries, err := os.ReadDir(p.out)
	must(t, err)
	for _, entry := range entries {
		info, err := entry.Info()
		must(t, err)
		wire += info.Size()
		if info.Size() > maxCompressed {
			t.Fatal("oversize")
		}
	}
	t.Logf("%d raw bytes, %d part files, %d output bytes with index and receipt (zeros)", n, len(entries)-2, wire)
}
