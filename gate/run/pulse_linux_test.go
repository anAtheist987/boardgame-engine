//go:build split_gate

package run

import (
	"os"
	"sync"
	"testing"
	"time"
)

// Poll the same private-file checks used by Status while the real worker
// replaces the pulse. Some Linux filesystems can report a zero-link old
// inode to a racing lstat even though the name always points to a good file.
// Run the split gate on a disk-backed Linux temporary directory.
func TestHeartbeatPublication(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	path := join(dir, "attempt.heartbeat")
	h := heartbeat{path, now, beat{"test", 1, now.UTC()}}
	must(t, save(path, h.pulse))
	stop := make(chan struct{})
	var readers sync.WaitGroup
	defer func() {
		close(stop)
		readers.Wait()
	}()
	for range 3 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			var previous uint64
			for {
				select {
				case <-stop:
					return
				default:
				}
				var p beat
				if err := load(path, &p); err != nil || p.Token != "test" || p.Counter < previous || p.Wall.IsZero() {
					t.Errorf("lost a valid heartbeat during atomic replacement: %v", err)
					return
				}
				previous = p.Counter
			}
		}()
	}
	until := time.Now().Add(8 * time.Second)
	for i := 0; i < 128 && time.Now().Before(until) && !t.Failed(); i++ {
		must(t, h.tick(time.Now()))
	}
	t.Logf("published %d valid pulses", h.pulse.Counter)
}

func TestHeartbeatRefusesLinks(t *testing.T) {
	dir := t.TempDir()
	path := join(dir, "attempt.heartbeat")
	must(t, save(path, beat{"test", 1, time.Now().UTC()}))
	link := join(dir, "alias")
	must(t, os.Link(path, link))
	var p beat
	refused(t, load(path, &p))
	must(t, os.Remove(link))
	must(t, os.Rename(path, link))
	refused(t, load(path, &p))
	must(t, os.Symlink(link, path))
	refused(t, load(path, &p))
}
