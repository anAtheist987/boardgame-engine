//go:build split_gate

package run

import (
	"os"
	"sync"
	"testing"
	"time"
)

// Run on a disk-backed Linux directory at GOMAXPROCS=1, nice 15.
// The real publisher continuously syncs and renames without a ticker.
func TestHeartbeatStress(t *testing.T) {
	s, h := livePulse(t)
	var readers sync.WaitGroup
	counts := [8]int{}
	stop := make(chan struct{})
	for i := range counts {
		readers.Add(1)
		go func() {
			defer readers.Done()
			var last uint64
			for {
				select {
				case <-stop:
					return
				default:
				}
				st, err := Status(s.root)
				if err != nil || st.Status != Running || st.Counter == 0 || st.Counter < last {
					t.Errorf("reader %d status %s counter %d after %d: %v", i, st.Status, st.Counter, last, err)
					return
				}
				last = st.Counter
				counts[i]++
			}
		}()
	}
	start := time.Now()
	for time.Since(start) < 60*time.Second && !t.Failed() {
		if err := h.tick(time.Now()); err != nil {
			t.Error(err)
			break
		}
	}
	close(stop)
	readers.Wait()
	t.Logf("elapsed %v, replacements %d, reads %v", time.Since(start), h.pulse.Counter-1, counts)
	for _, n := range counts {
		if n == 0 {
			t.Error("idle reader")
		}
	}
	if exists(s.path("FAILED")) {
		t.Fatal("false failure latch")
	}
}

func TestHeartbeatMissing(t *testing.T) {
	s, h := livePulse(t)
	must(t, os.Remove(h.path))
	start := time.Now()
	st, err := Status(s.root)
	must(t, err)
	if time.Since(start) < ttl || st.Status != Failed || !exists(s.path("FAILED")) {
		t.Fatal("missing heartbeat did not fail at liveness threshold", st)
	}
}

func TestHeartbeatMode(t *testing.T) {
	s, h := livePulse(t)
	must(t, os.Chmod(h.path, 0644))
	st, err := Status(s.root)
	must(t, err)
	if st.Status != Failed || !exists(s.path("FAILED")) {
		t.Fatal("public heartbeat accepted")
	}
}
