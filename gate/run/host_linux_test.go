package run

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func testGuard(a []string) error { return Guard(a) }
func hasConsole() bool           { return false }

func TestProcStatRead(t *testing.T) {
	const stat = "/proc/42/stat"
	const boot = "/proc/sys/kernel/random/boot_id"
	const id = "00112233-4455-6677-8899-aabbccddeeff"
	live := "42 (unit) S " + strings.Repeat("0 ", 18) + "123\n"
	message := errors.New("no such process")
	wrapped := func(path string, cause error) error {
		return fmt.Errorf("probe: %w", &os.PathError{Op: "read", Path: path, Err: cause})
	}
	for _, tc := range []struct {
		name, raw        string
		statErr, bootErr error
		want             string
		wantErr          error
	}{
		{"vanished", "", wrapped(stat, syscall.ESRCH), nil, "", nil},
		{"missing", "", wrapped(stat, syscall.ENOENT), nil, "", nil},
		{"denied", "", wrapped(stat, syscall.EACCES), nil, "", syscall.EACCES},
		{"partial I/O", live, wrapped(stat, syscall.EIO), nil, "", syscall.EIO},
		{"message only", "", message, nil, "", message},
		{"malformed", "42 (unterminated", nil, nil, "", invalid},
		{"truncated", "42 (unit) S 1", nil, nil, "", invalid},
		{"boot error", live, nil, wrapped(boot, syscall.ESRCH), "", syscall.ESRCH},
		{"live", live, nil, nil, id + "/123", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readProcess(42, func(path string) ([]byte, error) {
				switch path {
				case stat:
					return []byte(tc.raw), tc.statErr
				case boot:
					if tc.raw != live || tc.statErr != nil {
						t.Fatal("boot lookup without live stat")
					}
					return []byte(id + "\n"), tc.bootErr
				default:
					t.Fatal("unexpected path", path)
					return nil, invalid
				}
			})
			if got != tc.want || !errors.Is(err, tc.wantErr) {
				t.Fatalf("got (%q, %v), want (%q, %v)", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

// These serial tests deliberately orphan a process. Adopt it here before
// launch, then collect only the expected child after the closure assertions.
func armAdoption(t *testing.T) func(int, string, int) {
	t.Helper()
	const setSubreaper, getSubreaper = 36, 37
	var previous int32
	if _, _, e := syscall.Syscall6(syscall.SYS_PRCTL, getSubreaper, uintptr(unsafe.Pointer(&previous)), 0, 0, 0, 0); e != 0 {
		t.Fatal(e)
	}
	if previous == 0 {
		if _, _, e := syscall.Syscall6(syscall.SYS_PRCTL, setSubreaper, 1, 0, 0, 0, 0); e != 0 {
			t.Fatal(e)
		}
		t.Cleanup(func() {
			if _, _, e := syscall.Syscall6(syscall.SYS_PRCTL, setSubreaper, 0, 0, 0, 0, 0); e != 0 {
				t.Error(e)
			}
		})
	}
	return func(pid int, role string, want int) {
		if !validPID(pid) {
			t.Fatalf("invalid adopted %s PID", role)
		}
		t.Cleanup(func() {
			var status syscall.WaitStatus
			got, err := syscall.Wait4(pid, &status, syscall.WNOHANG, nil)
			if err != nil || got != pid || !status.Exited() || status.ExitStatus() != want {
				t.Errorf("expected adopted %s exit %d, got pid=%d status=%v err=%v", role, want, got, status, err)
				return
			}
			t.Logf("reaped adopted %s with expected exit %d", role, want)
		})
	}
}

func armWorkerLoss(t *testing.T) func(*store) error {
	expectExit := armAdoption(t)
	return func(s *store) error {
		var guard identity
		if err := load(s.path("guard"), &guard); err != nil || !validIdentity(guard) {
			return invalid
		}
		if birth, err := process(guard.PID); err != nil || birth != guard.Birth {
			return invalid
		}
		// Pin before checking the attempt lock and birth, then require
		// a live direct child on that same descriptor at delivery.
		err := withChild(s.j.Worker.PID, func(fd int) error {
			if alive, err := s.controllable(); err != nil || !alive {
				return invalid
			}
			return killChild(fd, liveChild, sendKill)
		})
		if err == nil {
			expectExit(guard.PID, "guard", 1)
		}
		return err
	}
}

func TestPrivate(t *testing.T) {
	dir := root(t)
	must(t, makeRoot(dir))
	must(t, privateRoot(dir))
	path := join(dir, "file")
	must(t, save(path, "value"))
	must(t, private(path, false))
	must(t, os.Link(path, join(dir, "link")))
	refused(t, private(path, false))
	must(t, os.Chmod(dir, 0755))
	refused(t, privateRoot(dir))
}

func TestWorkerAuthority(t *testing.T) {
	// Entirely synthetic. Even matching journal, pid and birth data
	// cannot authorize control without the worker's attempt lock.
	const birth = "00112233-4455-6677-8899-aabbccddeeff/123"
	lock := syscall.Flock_t{Type: syscall.F_WRLCK, Pid: 42}
	id := identity{42, birth}
	if !ownsLog(id, lock) {
		t.Fatal("rejected matching lock")
	}
	for _, bad := range []identity{{-42, birth}, {0, birth}, {1, birth}, {43, birth}, {42, ""}, {42, "boot/1"}, {42, birth + "/2"}, {42, birth + " "}} {
		if ownsLog(bad, lock) {
			t.Fatal("accepted forged identity", bad)
		}
	}
	for _, bad := range []syscall.Flock_t{{Type: syscall.F_UNLCK}, {Type: syscall.F_RDLCK, Pid: 42}, {Type: syscall.F_WRLCK, Pid: 42, Len: 1}} {
		if ownsLog(id, bad) {
			t.Fatal("accepted unrelated lock")
		}
	}
	if validToken(strings.Repeat("../", 10)+"ab") || validToken(strings.Repeat("a", 31)) {
		t.Fatal("unsafe attempt")
	}
}

func TestPinnedChild(t *testing.T) {
	// No syscall, process or real descriptor in any negative case.
	sends := 0
	send := func(fd int) error {
		sends++
		if fd != 17 {
			t.Fatal("changed handle")
		}
		return syscall.ESRCH // child vanished after ownership check
	}
	for _, cause := range []error{syscall.ECHILD, syscall.ENOSYS, syscall.EINVAL, syscall.EPERM, os.ErrProcessDone} {
		refused(t, killChild(17, func(int) error { return cause }, send))
	}
	check := func(fd int) error {
		if fd != 17 {
			t.Fatal("unexpected handle")
		}
		return nil
	}
	refused(t, killChild(-1, check, send))
	if sends != 0 || killChild(17, check, send) != syscall.ESRCH || sends != 1 {
		t.Fatal("unexpected signal or fallback", sends)
	}
}

// A direct child holds the real worker locks but blocks on a private pipe
// instead of servicing the force request. EOF releases it without a signal.
func TestKillPending(t *testing.T) {
	if len(os.Args) == 4 && os.Args[1] == "-test.run=^TestKillPending$" && os.Args[2] == "--" {
		s, err := open(os.Args[3])
		must(t, err)
		log, err := os.OpenFile(s.attempt("log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		must(t, err)
		defer log.Close()
		must(t, s.contain(log))
		defer s.lease.Close()
		birth, err := process(os.Getpid())
		must(t, err)
		s.j.Worker = identity{os.Getpid(), birth}
		s.j.Status = Running
		must(t, save(s.attempt("pid"), s.j.Worker))
		must(t, s.save())
		must(t, save(s.attempt("heartbeat"), beat{s.j.Token, 1, time.Now().UTC().Add(-2 * ttl)}))
		_, err = io.Copy(io.Discard, os.Stdin)
		must(t, err)
		return
	}
	dir := join(t.TempDir(), "parked")
	must(t, makeRoot(dir))
	p := plan(t, 1, "0s")
	exe := p.Units[0].Argv[0]
	m, err := pin(p, exe)
	must(t, err)
	must(t, save(join(dir, "plan"), m))
	must(t, create(dir, generation{1, "initial", sum(encode(m))}, nil))
	s, err := open(dir)
	must(t, err)
	s.j.Token = strings.Repeat("a", 32)
	must(t, s.save())
	c := exec.Command(exe, "-test.run=^TestKillPending$", "--", dir)
	c.Stderr = os.Stderr
	w, err := c.StdinPipe()
	must(t, err)
	must(t, c.Start())
	defer func() {
		w.Close()
		if c.ProcessState == nil {
			c.Wait()
		}
	}()
	until(t, func() bool { return exists(s.attempt("heartbeat")) })
	if st := status(t, dir); st.Status != Stalled || st.Closed || st.PID != c.Process.Pid {
		t.Fatal(st)
	}
	must(t, Kill(dir))
	if st := status(t, dir); st.Status != Failed || st.Closed {
		t.Fatal("mistook force request for closure", st)
	}
	if closed, err := treeClosed(s); err != nil || closed {
		t.Fatal("lost generation lease without a guard record", err)
	}
	_, err = Clear(dir, "still owned")
	refused(t, err)
	refused(t, Start(dir, p, Options{}))
	must(t, w.Close())
	must(t, c.Wait())
	await(t, dir, Failed)
}
