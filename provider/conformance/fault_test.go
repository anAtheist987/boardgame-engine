package conformance

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/examples/demo"
	k "bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/provider/remote"
	"bge.invalid/engine/wire"
)

func failed(t *testing.T, o k.Outcome) {
	t.Helper()
	if o.Result.Reject == nil || o.Result.Reject.Code != "PROVIDER_FAULT" || o.Step != nil || o.Publish != nil || o.Durable ||
		bytes.Contains(canon(t, o.Result), []byte(canary)) {
		t.Fatal("fault was not isolated")
	}
}

func TestHostile(t *testing.T) {
	before := runtime.NumGoroutine()
	for _, mode := range []string{"exit", "truncated", "extra", "duplicate", "wrong-id", "wrong-cb", "stopped", "oversize", "stderr", "fault", "repin", "hang", "callback-outside", "nested-hang", "noncanonical", "mutated-read"} {
		t.Run(mode, func(t *testing.T) {
			var logs bytes.Buffer
			prev := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(prev)
			path := filepath.Join(t.TempDir(), "pids")
			s := childSpec(mode, path)
			if mode == "hang" || mode == "nested-hang" {
				s.Timeout = 1500 * time.Millisecond
			}
			cr := vectors(t)("new")
			f, closeChild, err := remote.OpenManaged(s)
			check(t, err)
			defer closeChild()
			e := open(t, f, cr)
			failed(t, e.Prepare(cr, nil))
			checkDead := func(count int) {
				raw, err := os.ReadFile(path)
				check(t, err)
				ids := strings.Fields(string(raw))
				if len(ids) != count {
					t.Fatal("unexpected number of process starts", len(ids))
				}
				for _, id := range ids {
					n, err := strconv.Atoi(id)
					check(t, err)
					if !dead(n) {
						t.Fatal("child still running")
					}
				}
			}
			checkDead(1)
			next := e.Prepare(cr, nil)
			if mode == "repin" {
				failed(t, next)
			} else {
				publish(t, next)
			}
			check(t, closeChild())
			check(t, closeChild())
			checkDead(2)
			if strings.Contains(logs.String(), canary) {
				t.Fatal("private data in log")
			}
		})
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if runtime.NumGoroutine() > before {
		t.Fatal("goroutine leak")
	}
}

func TestDivergentReplay(t *testing.T) {
	cr := vectors(t)("new")
	o := open(t, demo.Factory(), cr).Prepare(cr, nil)
	publish(t, o)
	path := filepath.Join(t.TempDir(), "pids")
	f := factory(t, childSpec("diverge", path))
	e := open(t, f, cr)
	if e.Replay(cr, o.Result, o.Step) == nil {
		t.Fatal("accepted changed reduction")
	}
	if _, err := e.Checkpoint(); err == nil {
		t.Fatal("published failed replay")
	}
	assertDiscarded(t, path)
	check(t, e.Replay(cr, o.Result, o.Step))
}

func TestRestoreRefusesProjection(t *testing.T) {
	cr := vectors(t)("new")
	native := open(t, demo.Factory(), cr)
	first := native.Prepare(cr, nil)
	publish(t, first)
	data := checkpoint(t, native)
	path := filepath.Join(t.TempDir(), "pids")
	e := open(t, factory(t, childSpec("projection", path)), cr)
	if err := e.Restore(data, *first.Step); err == nil || err.Error() != "RULES_PINNED" {
		t.Fatal("unsafe restore result")
	}
	assertDiscarded(t, path)
	if _, err := e.Checkpoint(); err == nil {
		t.Fatal("failed restore changed the head")
	}
	check(t, e.Restore(data, *first.Step))
	if !bytes.Equal(data, checkpoint(t, e)) {
		t.Fatal("restore with a fresh child diverged")
	}
}

func TestCallbacks(t *testing.T) {
	for mode, reason := range map[string]string{"draw": "random", "all": "other-seat", "boundary": "hidden", "ignore": ""} {
		t.Run(mode, func(t *testing.T) {
			r := vectors(t)
			f := factory(t, childSpec(mode, ""))
			cr, c := r("new"), r("commit")
			e := open(t, f, cr)
			first := e.Prepare(cr, nil)
			publish(t, first)
			before := checkpoint(t, e)
			pre := e.Prepare(r("preview"), nil)
			if !bytes.Equal(before, checkpoint(t, e)) {
				t.Fatal("preview changed state")
			}
			if mode == "ignore" {
				failed(t, pre)
				return
			}
			p, ok := pre.Result.Data.(wire.PreviewData)
			if !ok || p.Stop == nil || p.Stop.Reason != reason || !p.Irreversible || len(p.Events) != 0 {
				t.Fatal("bad stop")
			}
			last := e.Prepare(c, nil)
			publish(t, last)
			if (mode == "draw") != (string(last.Step.Random) != "[]") {
				t.Fatal("random trace")
			}
			recovered := open(t, f, cr)
			check(t, recovered.Replay(cr, first.Result, first.Step))
			check(t, recovered.Replay(c, last.Result, last.Step))
			if !bytes.Equal(checkpoint(t, e), checkpoint(t, recovered)) {
				t.Fatal("replay mismatch")
			}
		})
	}
}
