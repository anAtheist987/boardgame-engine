package remote

import (
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"bge.invalid/engine/provider/proto"
)

func TestLeaderProof(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fd, pgid int
		groupErr error
		signo    int32
		waitErr  error
	}{
		{"missing-handle", -1, 17, nil, 0, nil},
		{"unrelated-group", 5, 18, nil, 0, nil},
		{"vanished", 5, 17, syscall.ESRCH, 0, nil},
		{"reused", 5, 17, nil, 0, syscall.ECHILD},
		{"unsupported", 5, 17, nil, 0, syscall.EINVAL},
		{"interrupted", 5, 17, nil, 0, syscall.EINTR},
		{"orphan-only", 5, 17, nil, int32(syscall.SIGCHLD), nil},
		{"live", 5, 17, nil, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group := func(pid int) (int, error) {
				if pid != 17 || tc.fd < 0 {
					t.Fatal("unexpected group lookup")
				}
				return tc.pgid, tc.groupErr
			}
			status := func(fd int) (int32, error) {
				if fd != 5 || tc.pgid != 17 || tc.groupErr != nil {
					t.Fatal("unexpected handle lookup")
				}
				return tc.signo, tc.waitErr
			}
			if liveLeader(17, tc.fd, group, status) != (tc.name == "live") {
				t.Fatal("wrong authority decision")
			}
		})
	}
}

// A private positive fixture exits on EOF. No signal is sent, even on
// failure. Its own timer also bounds its lifetime if the test is interrupted.
func TestGroupFixture(t *testing.T) {
	if os.Args[len(os.Args)-1] != "read-until-eof" {
		return
	}
	time.AfterFunc(5*time.Second, func() { os.Exit(2) })
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func TestOwnedGroup(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires unprivileged process")
	}
	for _, mode := range []string{"cleanup", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			spec := Spec{Command: os.Args[0], Args: []string{"-test.run=^TestGroupFixture$", "read-until-eof"}, Timeout: 100 * time.Millisecond}
			var cmd *exec.Cmd
			var calls []int
			p := launch(spec, func(c *exec.Cmd) (func(), error) {
				cmd = c
				return startGroup(c, func(group int) {
					if c.ProcessState != nil {
						t.Error("signal after Wait")
					}
					calls = append(calls, group)
				})
			})
			s := &session{&owner{spec: spec, child: p}}
			if mode == "cleanup" {
				if err := s.reap(); err != nil {
					t.Fatal(err)
				}
			} else if err := s.close(); err != proto.ErrProtocol {
				t.Fatal("silent child did not report private timeout")
			}
			p.kill() // retained timer callback after reap
			if len(calls) != 1 || calls[0] <= 1 || calls[0] != cmd.Process.Pid || calls[0] == syscall.Getpgrp() ||
				cmd.ProcessState == nil || !cmd.ProcessState.Success() || s.child != nil {
				t.Fatalf("unexpected group delivery or reap: %v, %v", calls, cmd.ProcessState)
			}
		})
	}
}
