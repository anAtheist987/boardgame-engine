//go:build unix

package remote

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"bge.invalid/engine/provider/proto"
)

func TestGroupAuthority(t *testing.T) {
	// All identities and both the witness and sink are inert.
	for _, tc := range []struct {
		name string
		pid  int
	}{
		{"negative", -7}, {"zero", 0}, {"one", 1}, {"changed", 17},
		{"replaced", 17}, {"waited", 17}, {"shared", 17}, {"unowned", 17}, {"owned", 17},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &os.Process{Pid: tc.pid}
			cmd := &exec.Cmd{Process: p}
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			switch tc.name {
			case "changed":
				p.Pid++
			case "replaced":
				cmd.Process = &os.Process{Pid: tc.pid}
			case "waited":
				cmd.ProcessState = new(os.ProcessState)
			case "shared":
				cmd.SysProcAttr.Setsid = false
			}
			calls := 0
			stopGroup(cmd, p, tc.pid, func(pid int) bool {
				if tc.name != "owned" && tc.name != "unowned" {
					t.Fatal("invalid identity reached ownership check")
				}
				return tc.name == "owned"
			}, func(group int) {
				if group != 17 {
					t.Fatal("wrong group")
				}
				calls++
			})
			if (tc.name == "owned" && calls != 1) || (tc.name != "owned" && calls != 0) {
				t.Fatalf("sink calls = %d", calls)
			}
		})
	}
}

func TestRefusedStopBoundsWait(t *testing.T) {
	// Model a provider that ignores EOF. Never attach it to an OS process.
	release := make(chan struct{})
	defer close(release)
	o := &owner{child: &process{kill: func() {}, wait: func() error {
		<-release
		return nil
	}}}
	result := make(chan error, 1)
	go func() { result <- o.reap() }()
	select {
	case err := <-result:
		if err != proto.ErrProtocol || !o.closed || o.child != nil {
			t.Fatal("stuck provider did not retire factory privately")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("wait blocked cleanup")
	}
}
