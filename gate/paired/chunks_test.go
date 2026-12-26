package paired

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"bge.invalid/engine/gate/paired/bridge"
)

// Model only an export job and the remote client's atomic file handoff.
// Any attempt to launch, clear, or query a different job fails the test.
type partTransport struct {
	t               *testing.T
	m               Manifest
	ret             Return
	root, out, name string
	queue           bool
	starts          int
	requests        map[string]int
	drop            string
	status          string
}

func (p *partTransport) queued() bool     { return p.queue }
func (p *partTransport) site() remoteSite { return remoteSite{p, "/runs"} }
func (p *partTransport) Call(args ...string) (string, error) {
	p.t.Helper()
	pin, want := p.m.Linux.Revision, p.ret.Linux
	if args[0] == "start" {
		p.starts++
		if len(args) != 5 || p.starts != 1 || args[2] != pin || args[3] != "--" || args[4] != p.site().command(p.m, "export", want) {
			p.t.Fatalf("unexpected start")
		}
		p.name = args[1]
		if p.queue {
			return "[pool] " + p.name + " queued position 1, 4 cores free, io some avg10=0.25%, running=3, lanes=54, cpu_limit=54\n", nil
		}
		return "[remote] started " + p.name + " at " + pin[:12] + " pid 123\n", nil
	}
	if args[1] != p.name {
		p.t.Fatal("job changed")
	}
	switch args[0] {
	case "status":
		if p.status != "" {
			return p.status, nil
		}
		if p.queue {
			return "[pool] " + p.name + " finished, exit 0 CPUs 2,3, heartbeat 34 s ago, io some avg10=unknown, running=0, lanes=54, cpu_limit=54\ncommit " + pin + "\n" + hash(want) + "\n", nil
		}
		return "[remote] finished, exit 0\ncommit " + pin[:12] + ", log 1 lines, out 4K\n" + hash(want) + "\n", nil
	case "fetch":
		if len(args) != 5 || args[3] != "--file" {
			p.t.Fatal("unbounded fetch")
		}
		dir, file := args[2], args[4]
		p.requests[file]++
		b, err := os.ReadFile(join(p.out, file))
		if err != nil {
			return "", err
		}
		must(p.t, os.MkdirAll(join(dir, "out"), 0700))
		for path, data := range map[string][]byte{"exit": []byte("0\n"), "commit": []byte(pin + "\n"), "log": []byte(hash(want) + "\n"), "out/" + file: b} {
			must(p.t, bridge.WriteNew(join(dir, path), data))
		}
		if file == p.drop {
			return "", io.ErrUnexpectedEOF
		}
		return "", nil
	}
	p.t.Fatal("unexpected operation", args[0])
	return "", refused
}

func partsFixture(t *testing.T) *partTransport {
	root := join(t.TempDir(), "job")
	must(t, bridge.MakePrivate(root))
	out := join(root, "out")
	must(t, os.Mkdir(out, 0700))
	m := example(t, 1, 1)
	return &partTransport{t: t, root: root, out: out, m: m, ret: Return{Attempt: m.Job, Manifest: hash(m)}, requests: map[string]int{}}
}

func (p *partTransport) encode(src io.Reader, width int) int64 {
	p.t.Helper()
	h := sha256.New()
	w := chunkWriter{dir: p.out, size: width}
	n, err := io.Copy(io.MultiWriter(&w, h), src)
	must(p.t, err)
	must(p.t, w.finish())
	p.ret.Linux.Archive = fmt.Sprintf("%x", h.Sum(nil))
	must(p.t, bridge.WriteNew(join(p.out, "receipt"), bytesOf(p.ret.Linux)))
	must(p.t, bridge.WriteNew(join(p.out, "index"), w.index))
	return n
}

func (p *partTransport) fetch(size int64, width int) error {
	return p.site().download(p.m, join(p.root, "cache"), join(p.root, "peer"), p.ret, size, width)
}

func TestChunkResume(t *testing.T) {
	const width = 4096
	data := bytes.Repeat([]byte("synthetic closed units\n"), 13000)
	p := partsFixture(t)
	p.queue = true
	n := p.encode(bytes.NewReader(data), width)
	p.drop = partName(32)
	deny(t, p.fetch(n, width))
	if !bridge.Absent(join(p.root, "peer")) || !bridge.Absent(join(p.root, "cache/"+p.drop)) {
		t.Fatal("interrupted fetch was promoted")
	}
	p.drop = ""
	deny(t, p.fetch(n-1, width))
	p.ret.Parent = nonce()
	deny(t, p.fetch(n, width))
	p.ret.Parent = ""
	good := "[pool] " + p.name + " finished, exit 0\ncommit " + p.m.Linux.Revision + "\n" + hash(p.ret.Linux) + "\n"
	for _, bad := range []string{
		strings.Replace(good, "exit 0", "exit 1", 1),
		strings.Replace(good, "exit 0", "exit 0, io some avg10=unknown, running=1, lanes=2, cpu_limit=54 extra", 1),
		strings.Replace(good, p.name, p.m.Origin, 1),
		strings.Replace(good, p.m.Linux.Revision, p.m.Linux.Revision[:12], 1),
		strings.Replace(good, hash(p.ret.Linux), nonce(), 1),
		good + "untrusted output\n",
	} {
		p.status = bad
		deny(t, p.fetch(n, width))
	}
	p.status = ""
	must(t, p.fetch(n, width))
	raw, err := os.ReadFile(join(p.root, "peer/out/run.tar"))
	must(t, err)
	count := (len(data) + width - 1) / width
	if !bytes.Equal(data, raw) || p.starts != 1 || len(p.requests) != count+2 {
		t.Fatal("resume changed archive or job")
	}
	for file, calls := range p.requests {
		want := 1
		if file == partName(32) {
			want = 2
		}
		if calls != want {
			t.Fatal(file, calls)
		}
	}
	t.Logf("%d parts, one export, retried only the interrupted part", count)
}

func TestChunkReject(t *testing.T) {
	const width = 4096
	for _, change := range []string{"compressed", "index", "metadata", "extra", "receipt", "wrong raw hash", "size", "order", "link"} {
		t.Run(change, func(t *testing.T) {
			p := partsFixture(t)
			n := p.encode(bytes.NewReader(append(bytes.Repeat([]byte("a"), width), bytes.Repeat([]byte("b"), width+1)...)), width)
			if change == "wrong raw hash" {
				// Even a matching log, index and receipt cannot replace Snapshot.Archive.
				p.ret.Linux.Archive = nonce()
				must(t, os.WriteFile(join(p.out, "receipt"), bytesOf(p.ret.Linux), 0600))
				deny(t, p.fetch(n, width))
				return
			}
			p.drop = partName(2)
			deny(t, p.fetch(n, width))
			p.drop = ""
			dir := join(p.root, "cache/"+partName(0))
			first := join(dir, "out/"+partName(0))
			switch change {
			case "compressed":
				b, e := os.ReadFile(first)
				must(t, e)
				b[4] ^= 1 // timestamp only, still a valid gzip of the same bytes
				must(t, os.WriteFile(first, b, 0600))
			case "index":
				must(t, os.Truncate(join(p.root, "cache/index/out/index"), 1))
			case "metadata":
				must(t, os.WriteFile(join(dir, "commit"), []byte(strings.Repeat("2", 40)+"\n"), 0600))
			case "extra":
				must(t, bridge.WriteNew(join(dir, "out/extra"), nil))
			case "receipt":
				must(t, os.Truncate(join(p.root, "cache/receipt/out/receipt"), 0))
			case "order":
				b, e := os.ReadFile(join(p.out, partName(1)))
				must(t, e)
				must(t, os.WriteFile(first, b, 0600))
			case "size":
				n++
			case "link":
				must(t, os.Link(first, join(p.root, "alias")))
			}
			deny(t, p.fetch(n, width))
			if p.starts != 1 || p.requests[partName(0)] != 1 {
				t.Fatal("replaced corrupt evidence")
			}
		})
	}
}

func TestChunkExpansion(t *testing.T) {
	root := join(t.TempDir(), "job")
	must(t, bridge.MakePrivate(root))
	gzipData := func(n int) []byte {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		_, err := z.Write(make([]byte, n))
		must(t, err)
		must(t, z.Close())
		return b.Bytes()
	}
	data := gzipData(1024)
	bad := bytes.Clone(data)
	bad[len(bad)-8] ^= 1
	for i, b := range [][]byte{gzipData(4 << 20), gzipData(1023), bad, data[:len(data)-1], append(bytes.Clone(data), 0), append(bytes.Clone(data), gzipData(0)...)} {
		path := join(root, number(i))
		must(t, bridge.WriteNew(path, b))
		var dst bytes.Buffer
		deny(t, expandPart(&dst, path, 1024))
		if dst.Len() > 1024 {
			t.Fatal("expanded beyond independent bound")
		}
	}
}

func TestQueuedShellEnvelope(t *testing.T) {
	s := "[pool] sh-KJLD2 queued position 3, 1 cores free\n{}\n[pool] sh-KJLD2 exit 0\n"
	got, err := shellReply(s)
	if err != nil || got != "{}\n" {
		t.Fatal("bad envelope")
	}
	metrics := ", io some avg10=34.15%, running=2, lanes=2, cpu_limit=54"
	withMetrics := strings.Replace(s, "cores free", "cores free"+metrics, 1)
	got, err = shellReply(strings.Replace(withMetrics, "{}", "payload"+metrics, 1))
	if err != nil || got != "payload"+metrics+"\n" {
		t.Fatal("queue framing changed the payload")
	}
	_, err = shellReply(strings.Replace(withMetrics, "cpu_limit=54", "cpu_limit=54 extra", 1))
	deny(t, err)
	for _, bad := range []string{"{}\n", s + "\n", strings.Replace(s, "sh-KJLD2", "sh-OTHER", 1), strings.Replace(s, "exit 0", "exit 2", 1)} {
		_, e := shellReply(bad)
		deny(t, e)
	}
}
