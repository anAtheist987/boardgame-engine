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
)

type pulseTransport struct {
	t             *testing.T
	reply         string
	starts, stops int
}

func (*pulseTransport) queued() bool { return true }
func (q *pulseTransport) Call(a ...string) (string, error) {
	switch a[0] {
	case "start":
		q.starts++
		return "", io.ErrUnexpectedEOF
	case "pulse":
		if len(a) == 5 {
			q.stops++
		}
		return q.reply, nil
	default:
		q.t.Fatal("unexpected shell or dispatch")
	}
	return "", refused
}

func TestAdmission(t *testing.T) {
	m := example(t, 3, 2)
	l := launch{m.Job, 0, 2, Snapshot{}}
	q := &pulseTransport{t: t}
	r := remoteSite{q, "/runs"}
	first := run.Observation{Token: "token", Birth: "birth", State: run.State{Generation: 1, PID: 7, Counter: 1, Status: run.Running}}
	closed := first
	closed.State.Closed = true
	closed.State.Status = run.Stopped
	closed.State.Completed = 1
	p := peerPulse{Binding: binding(m, l), CPUs: "2,3", First: first, Now: closed}
	// An automatic prefix stop cannot stand in for a requested stop.
	reply := func(p peerPulse) string { return "finished 2,3\n" + string(bytesOf(p)) + "\n" }
	q.reply = reply(p)
	_, err := r.peer(m, l, first, true)
	deny(t, err)
	q.stops = 0
	p.StopAcknowledged = true
	q.reply = reply(p)
	got, err := r.peer(m, l, first, true)
	must(t, err)
	if got != p || q.stops != 1 {
		t.Fatal("stop acknowledgement")
	}
	for _, change := range []func(*peerPulse){
		func(p *peerPulse) { p.Binding = nonce() },
		func(p *peerPulse) { p.CPUs = "1,3" },
		func(p *peerPulse) { p.Now.Birth = "stale" },
		func(p *peerPulse) { p.First.Token = "other" },
		func(p *peerPulse) { p.Now.State.Completed = 3 },
		func(p *peerPulse) { p.Now.State.PID++ },
		func(p *peerPulse) { p.Now.State.Status = run.Failed },
		func(p *peerPulse) { p.Now = first },
	} {
		bad := p
		change(&bad)
		q.reply = reply(bad)
		_, err = r.peer(m, l, first, false)
		deny(t, err)
	}
	q.reply = reply(p)
	for _, bad := range []launch{{m.Job, 1, 2, Snapshot{}}, {nonce(), 0, 2, Snapshot{}}, {m.Job, 0, 3, Snapshot{}}} {
		_, err = r.peer(m, bad, first, false)
		deny(t, err)
	}
	for _, s := range []string{"queued\n", "running 2,3\n\n", reply(p) + "extra\n", strings.Replace(reply(p), "finished", "failed", 1)} {
		q.reply = s
		_, err = r.peer(m, l, first, false)
		deny(t, err)
	}
	root := join(t.TempDir(), "job")
	must(t, bridge.MakePrivate(root))
	c := controller{root: root, m: m, remote: r}
	must(t, c.history())
	deny(t, c.launch(rehearsal{}, false))
	deny(t, c.history())
	if q.starts != 1 || !bridge.Absent(c.native()) {
		t.Fatal("redispatch after uncertain acknowledgement")
	}
}

func TestQueueBudget(t *testing.T) {
	file := join(t.TempDir(), "site")
	for _, tc := range []struct {
		timeout int
		want    time.Duration
	}{{0, 24*time.Hour + time.Minute}, {901, 961 * time.Second}, {604800, 7*24*time.Hour + time.Minute}} {
		must(t, os.WriteFile(file, bytesOf(map[string]any{"queueCommand": "/q", "runsRoot": "/runs", "timeout": tc.timeout}), 0600))
		r, _, err := site(file)
		must(t, err)
		if r.waitBudget() != tc.want {
			t.Fatal("lost admission time")
		}
	}
	var b replyBuffer
	_, err := io.Copy(&b, io.LimitReader(bytes.NewReader(make([]byte, responseLimit+1)), responseLimit+1))
	deny(t, err)
	if b.Len() > responseLimit {
		t.Fatal("oversized response")
	}
}

func TestChunkOversize(t *testing.T) {
	p := partsFixture(t)
	n := p.encode(strings.NewReader("parts"), 4)
	// Model an oversized cached part with a sparse file. Do not copy its
	// contents through the fake network just to check the length.
	p.drop = partName(1)
	deny(t, p.fetch(n, 4))
	p.drop = ""
	path := join(p.root, "cache/"+partName(0)+"/out/"+partName(0))
	must(t, os.Truncate(path, maxCompressed+1))
	deny(t, p.fetch(n, 4))
	if !bridge.Absent(join(p.root, "peer")) || p.starts != 1 || p.requests[partName(1)] != 1 {
		t.Fatal("promoted oversized part or dispatched again")
	}
}
