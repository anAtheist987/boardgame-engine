package paired

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
)

// Report the actual inherited affinity, independently checked against the
// CPUs recorded by the queue. The native worker and guards inherit this mask.
func affinity() string {
	var mask [1024]byte
	n, _, errno := syscall.RawSyscall(syscall.SYS_SCHED_GETAFFINITY, 0, uintptr(len(mask)), uintptr(unsafe.Pointer(&mask[0])))
	if errno != 0 || n > uintptr(len(mask)) {
		return ""
	}
	var cpus []string
	for i, b := range mask[:n] {
		for j := 0; j < 8; j++ {
			if b&(1<<j) != 0 {
				cpus = append(cpus, number(8*i+j))
			}
		}
	}
	return strings.Join(cpus, ",")
}

// Stay in the admitted foreground command until G1 verifies worker AND guard
// closure. Losing this command also terminates the setsid worker, including
// on queue timeout, before another unit can be started.
func admit(m Manifest, raw []byte, out io.Writer) error {
	var l launch
	dir := os.Getenv("BGE_OUT")
	if !bridge.Canonical(raw, &l) || !bridge.Private(dir) || filepath.Base(filepath.Dir(dir)) != jobName(m, l) ||
		os.Getenv("GOMAXPROCS") != number(m.Plan.LinuxWidth) || os.Setenv("BGE_PEER_PARENT", number(os.Getpid())) != nil {
		return refused
	}
	// PR_SET_PDEATHSIG follows the thread which forked, not the process.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cpus := affinity()
	if cpus == "" || strings.Count(cpus, ",")+1 != m.Plan.LinuxWidth {
		return refused
	}
	root := join(filepath.Dir(m.Linux.Runner), "run")
	first, err := start(root, m, m.Linux, l)
	if err != nil || !live(first, l.From, l.Limit) {
		return refused
	}
	p := peerPulse{Binding: binding(m, l), CPUs: cpus, First: first, Now: first}
	var published run.Observation
	stop := join(dir, "stop-"+hash(first))
	for {
		if p.Now != published {
			tmp := join(dir, "pulse.tmp")
			if bridge.WriteNew(tmp, bytesOf(p)) != nil || os.Rename(tmp, join(dir, "pulse")) != nil {
				return refused
			}
			published = p.Now
		}
		if p.Now.State.Closed {
			_, err = fmt.Fprintln(out, hash(p))
			return err
		}
		if !bridge.Absent(stop) {
			if !bridge.Private(stop) {
				return refused
			}
			result, e := run.Stop(root, 30*time.Second)
			if e != nil || !result.Closed || !result.Acknowledged {
				return refused
			}
			p.StopAcknowledged = true
		} else {
			time.Sleep(250 * time.Millisecond)
		}
		now, e := run.Observe(root, nil)
		if e != nil || !continuity(p.Now, now, l.From, l.Limit) {
			return refused
		}
		p.Now = now
	}
}
