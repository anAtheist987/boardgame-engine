package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func makeRoot(path string) error { return os.Mkdir(path, 0700) }
func openChecked(path string, mode privateAccess) (*os.File, error) {
	// Never follow a symlink or block on a planted FIFO.
	flags := syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if mode == appendPrivate {
		flags |= os.O_WRONLY | os.O_APPEND
	}
	if mode == runRoot || mode == privateDir {
		flags |= syscall.O_DIRECTORY
	}
	f, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return nil, err
	}
	if err := checkHandle(f, mode); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func checkHandle(f *os.File, mode privateAccess) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	sys := st.Sys().(*syscall.Stat_t)
	if sys.Uid != uint32(os.Geteuid()) || st.Mode().Perm()&0077 != 0 {
		return invalid
	}
	if mode == runRoot || mode == privateDir {
		if !st.IsDir() || st.Mode().Perm() != 0700 {
			return invalid
		}
		return nil
	}
	if !st.Mode().IsRegular() || sys.Nlink > 1 {
		return invalid
	}
	if sys.Nlink == 0 {
		return replaced
	}
	return nil
}

func syncDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func tryLock(root string) (func(), error) {
	f, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if err == syscall.EWOULDBLOCK {
			return nil, busy
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

func validPID(pid int) bool { return pid > 1 && pid <= 1<<31-1 }

func validIdentity(id identity) bool {
	boot, ticks, ok := strings.Cut(id.Birth, "/")
	if !validPID(id.PID) || !ok || len(boot) != 36 {
		return false
	}
	for i, c := range boot {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	n, err := strconv.ParseUint(ticks, 10, 64)
	return err == nil && n > 0 && strconv.FormatUint(n, 10) == ticks
}

func process(pid int) (string, error) {
	return readProcess(pid, os.ReadFile)
}

func readProcess(pid int, readFile func(string) ([]byte, error)) (string, error) {
	if !validPID(pid) {
		return "", invalid
	}
	raw, err := readFile(fmt.Sprintf("/proc/%d/stat", pid))
	// Exit before open can yield ENOENT, exit between open and read ESRCH.
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	end := strings.LastIndexByte(string(raw), ')')
	if end < 0 {
		return "", invalid
	}
	fields := strings.Fields(string(raw[end+1:]))
	if len(fields) < 20 {
		return "", invalid
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return "", nil
	}
	boot, err := readFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(boot)) + "/" + fields[19], nil
}

// A detached worker need not be the controller's child. Only the worker
// opens this attempt's lifecycle log for writing. Its POSIX record lock
// identifies the owning PID until finalization under the root lock.
func (s *store) contain(log *os.File) error {
	if err := syscall.FcntlFlock(log.Fd(), syscall.F_SETLK, &syscall.Flock_t{Type: syscall.F_WRLCK}); err != nil {
		return err
	}
	f, err := openChecked(s.dir, privateDir)
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return err
	}
	s.lease = f
	return nil
}

func (s *store) controllable() (bool, error) {
	alive, err := s.live()
	if err != nil || !alive {
		return false, err
	}
	f, err := openChecked(s.attempt("log"), readPrivate)
	if err != nil {
		return false, err
	}
	defer f.Close()
	lk := syscall.Flock_t{Type: syscall.F_RDLCK}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &lk); err != nil {
		return false, err
	}
	if !ownsLog(s.j.Worker, lk) {
		return false, invalid
	}
	return true, nil
}

func ownsLog(id identity, lk syscall.Flock_t) bool {
	return validIdentity(id) && lk.Type == syscall.F_WRLCK && int(lk.Pid) == id.PID && lk.Start == 0 && lk.Len == 0
}

// The durable latch is the force request. No controller signals a worker.
func (s *store) forceWorker() error {
	if err := s.latch("forced termination"); err != failed {
		return err
	}
	return nil
}

func command(ctx context.Context, argv []string) *exec.Cmd {
	return exec.CommandContext(ctx, argv[0], argv[1:]...)
}
func dispatch(argv []string) (int, error) {
	c := exec.Command(argv[0], argv[1:]...)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return 0, err
	}
	// Reap in long-lived launchers. A short-lived launcher can exit immediately.
	go c.Wait()
	return c.Process.Pid, nil
}
func treeClosed(s *store) (bool, error) {
	// Missing or stale guard metadata cannot override an inherited live lock.
	release, err := tryLock(s.dir)
	if err == busy {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	release()
	path := s.path("guard")
	if !exists(path) {
		return true, nil
	}
	var id identity
	if err := load(path, &id); err != nil {
		return false, err
	}
	if !validIdentity(id) {
		return false, invalid
	}
	got, err := process(id.PID)
	return got != id.Birth, err
}

// A separate subreaper stays alive on supervisor loss. Its only control
// channel is a pipe whose write end is held solely by the worker.
func execute(ctx context.Context, s *store, u Unit, out, log *os.File) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	c := exec.Command(exe, append([]string{"guard"}, u.Argv...)...)
	c.Dir = s.dir
	c.ExtraFiles = []*os.File{s.lease}
	c.Stdout, c.Stderr = out, log
	c.Env = environment(s, u)
	w, err := c.StdinPipe()
	if err != nil {
		return err
	}
	defer w.Close()
	if err = c.Start(); err != nil {
		return err
	}
	pid := c.Process.Pid
	birth, err := process(pid)
	// Require pidfd_open and waitid(P_PIDFD) before admitting any unit.
	if err == nil {
		err = withChild(pid, liveChild)
	}
	if err == nil && validIdentity(identity{pid, birth}) {
		err = save(s.path("guard"), identity{pid, birth})
	} else {
		err = failed
	}
	// Keep the guard unreaped while binding its identity.
	wait := make(chan error, 1)
	go func() { wait <- c.Wait() }()
	if err == nil && exists(s.path("FAILED")) {
		err = failed
	}
	if err == nil {
		_, err = w.Write([]byte{1})
	}
	if err == nil {
		poll := time.NewTicker(100 * time.Millisecond)
		defer poll.Stop()
		for err == nil {
			select {
			case err = <-wait:
				return err
			case <-ctx.Done():
				err = ctx.Err()
			case <-poll.C:
				if exists(s.path("FAILED")) {
					err = failed
				}
			}
		}
	}
	w.Close()
	select {
	case <-wait:
	case <-time.After(5 * time.Second):
	}
	return err
}

// Guard runs only in the private helper process. Before accepting work,
// arrange to adopt even double-forked children that change process group.
func Guard(argv []string) error {
	if len(argv) == 0 {
		return invalid
	}
	// The generation lease survives worker loss but never enters a unit.
	syscall.CloseOnExec(3)
	if _, _, e := syscall.Syscall6(syscall.SYS_PRCTL, 36, 1, 0, 0, 0, 0); e != 0 {
		return e
	}
	var ready [1]byte
	if _, err := io.ReadFull(os.Stdin, ready[:]); err != nil || ready[0] != 1 {
		return invalid
	}
	lost := make(chan struct{})
	go func() { var b [1]byte; os.Stdin.Read(b[:]); close(lost) }()
	c := exec.Command(argv[0], argv[1:]...)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	fd := -1
	c.SysProcAttr = &syscall.SysProcAttr{PidFD: &fd}
	if err := c.Start(); err != nil {
		return err
	}
	if fd >= 0 {
		defer syscall.Close(fd)
	}
	wait := make(chan error, 1)
	go func() { wait <- c.Wait() }()
	var result error
	select {
	case result = <-wait:
	case <-lost:
		_ = killChild(fd, liveChild, sendKill)
		// If signaling is denied, retain the lease until actual exit.
		<-wait
		result = failed
	}
	// A successful command with surviving descendants is itself a failure.
	// Do not reap between enumerating and signaling our own children.
	for {
		pid, err := syscall.Wait4(-1, nil, syscall.WNOHANG, nil)
		if err == syscall.ECHILD {
			return result
		}
		if err == syscall.EINTR {
			continue
		}
		if pid > 0 {
			continue
		}
		result = failed
		files, _ := filepath.Glob("/proc/self/task/*/children")
		for _, name := range files {
			raw, err := os.ReadFile(name)
			if err != nil {
				continue
			}
			for _, field := range strings.Fields(string(raw)) {
				if id, err := strconv.Atoi(field); err == nil && strconv.Itoa(id) == field {
					_ = withChild(id, func(fd int) error { return killChild(fd, liveChild, sendKill) })
				}
			}
		}
		// Block for a real exit even if the kernel refused a signal. A
		// timeout must not release the lease with children still alive.
		_, _ = syscall.Wait4(-1, nil, 0, nil)
	}
}
