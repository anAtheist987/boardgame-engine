package remote

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// Linux only. Simulate the remote endpoint in disposable directories.
func TestQuoteBash(t *testing.T) {
	rng := rand.New(rand.NewSource(726))
	cases := []string{"", "$()", "'", "\"", "`", ";", "&&", "\n", "\r", "\x00", "-v", "?*[]", "λ☀", "a=b"}
	for range 8192 {
		b := make([]byte, rng.Intn(80))
		rng.Read(b)
		cases = append(cases, string(b))
	}
	var script, want bytes.Buffer
	total := 0
	flush := func() {
		if script.Len() == 0 {
			return
		}
		got, err := exec.Command("bash", "-c", script.String()).Output()
		if err != nil || !bytes.Equal(got, want.Bytes()) {
			t.Fatalf("roundtrip near %d: %v", total, err)
		}
		script.Reset()
		want.Reset()
	}
	for _, s := range cases {
		q, err := Quote(s)
		if err != nil {
			if !strings.ContainsAny(s, "\x00\r\n") {
				t.Fatal(err)
			}
			continue
		}
		fmt.Fprintf(&script, "printf '%%s\\000' %s\n", q)
		want.WriteString(s)
		want.WriteByte(0)
		total++
		if script.Len() > 48000 {
			flush()
		}
	}
	flush()
	if total < 4000 {
		t.Fatal(total)
	}
	t.Log("byte-exact round trips", total, "of", len(cases))
}

func fixture(t *testing.T) (Config, string) {
	t.Helper()
	dir := t.TempDir() + "/test ' $()"
	c := Config{Host: "local", RepoPath: dir + "/repo", RunsRoot: dir + "/runs", WorkRoot: dir + "/work", InputsRoot: dir + "/inputs", InputPatterns: []string{"data/**"}, GitRemote: "local"}
	put(t, c.RepoPath+"/tracked", "original")
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = c.RepoPath
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s", err, b)
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "-q")
	git("add", "tracked")
	git("-c", "user.name=fixture", "-c", "user.email=test@example.invalid", "commit", "-qm", "test")
	sha := git("rev-parse", "HEAD")
	git("update-ref", "refs/gate/"+sha, sha)
	return c, sha
}

func simulate(script string) (string, int) {
	cmd := exec.Command("bash", "-c", script)
	b, err := cmd.CombinedOutput()
	code, err := exitCodeOf(err)
	if err != nil {
		return err.Error(), 1
	}
	return string(b), code
}

// Exercise a real SIGTERM without shell PID expansion. The fixture owns the
// only wait, checks the kernel child handle and forwards the shell status.
func termCommand(t *testing.T) string {
	t.Helper()
	bin := buildFakeBinary(t, "term", `package main
import ("os"; "os/exec"; "syscall"; "unsafe")
func main() {
	fd := -1
	cmd := exec.Command("sleep", "2")
	cmd.SysProcAttr = &syscall.SysProcAttr{PidFD: &fd}
	if cmd.Start() != nil { os.Exit(2) }
	defer cmd.Wait()
	if fd < 0 { return }
	defer syscall.Close(fd)
	const pPIDFD = 3
	var info [16]uint64
	_, _, err := syscall.Syscall6(syscall.SYS_WAITID, pPIDFD, uintptr(fd),
		uintptr(unsafe.Pointer(&info)), syscall.WEXITED|syscall.WNOHANG|syscall.WNOWAIT, 0, 0)
	if err != 0 || info[0] != 0 || cmd.Process.Signal(syscall.SIGTERM) != nil { return }
	if cmd.Wait() == nil { os.Exit(2) }
	status := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !status.Signaled() || status.Signal() != syscall.SIGTERM { os.Exit(2) }
	os.Exit(128 + int(status.Signal()))
}`)
	q, err := Quote(bin)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestRemotePathsAndGate(t *testing.T) {
	c, sha := fixture(t)
	c.Env = map[string]string{"TEST_VALUE": "quote ' ; $() *"}
	gate := func(args ...string) (string, int) {
		script, err := BuildGateScript(c, sha, args)
		if err != nil {
			t.Fatal(err)
		}
		return simulate(script)
	}
	if b, rc := gate("printf changed > tracked; exit 23"); rc != 23 {
		t.Fatal(b, rc)
	}
	if b, rc := gate("test \"$(cat tracked)\" = original && printf '%s' \"$TEST_VALUE\""); rc != 0 || !strings.Contains(b, c.Env["TEST_VALUE"]) {
		t.Error("unclean checkout", b, rc)
	}
	if b, rc := gate(termCommand(t)); rc != 143 {
		t.Error("signal", b, rc)
	}
	if b, rc := gate("exit", "19"); rc != 19 {
		t.Error("argv status", b, rc)
	}
	if err := os.Symlink(t.TempDir(), c.RunsRoot); err != nil {
		t.Fatal(err)
	}
	s, err := BuildStartScript(c, "new", sha, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	if b, rc := simulate(s); rc == 0 {
		t.Error("accepted symlink root", b)
	}
}

func TestRunState(t *testing.T) {
	c := testConfig()
	c.RunsRoot = t.TempDir()
	run := c.RunsRoot + "/job"
	put(t, run+"/log", "")
	put(t, run+"/out/result", "work")
	put(t, run+"/commit", testSHA)
	status, err := BuildStatusScript(c, "job")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(status, "kill") {
		t.Fatal("status must never signal")
	}
	fetch, err := BuildFetchCommand(c, "job")
	if err != nil {
		t.Fatal(err)
	}
	check := func(want RunState) {
		b, rc := simulate(status)
		if rc != 0 || ParseStatus("job", b).State != want {
			t.Errorf("want %s: %s (%d)", want, b, rc)
		}
	}
	check("starting")
	if b, rc := simulate(fetch); rc == 0 || strings.Contains(b, "out/result") {
		t.Error("streamed incomplete run", rc)
	}
	for _, bad := range []string{"", "0", "1", "-42", "42\x00", "42\n43", "2147483648"} {
		put(t, run+"/pid", bad)
		if b, rc := simulate(status); rc != 2 {
			t.Errorf("accepted pid %q: %s (%d)", bad, b, rc)
		}
	}
	put(t, run+"/pid", "424242\n")
	f, err := os.Open(run + "/pid")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	put(t, run+"/heartbeat", "1")
	check(StateStale)
	put(t, run+"/heartbeat", fmt.Sprint(time.Now().Unix()))
	check(StateRunning)
	// Reusing the same PID text in a replacement file cannot inherit the lock.
	if err := os.Rename(run+"/pid", run+"/old"); err != nil {
		t.Fatal(err)
	}
	put(t, run+"/pid", "424242\n")
	check(StateDead)
	put(t, run+"/exit", "9")
	check(StateFinished)
	if err := os.Symlink(run, c.RunsRoot+"/alias"); err != nil {
		t.Fatal(err)
	}
	s, _ := BuildFetchCommand(c, "alias")
	if _, rc := simulate(s); rc == 0 {
		t.Error("followed run link")
	}
}

func TestHeartbeatClosure(t *testing.T) {
	adoptFixtures(t)
	// Run just the foreground wrapper in a private directory. An exec bypasses
	// shell cleanup, then drops all descriptors on exit without any signal.
	for _, abrupt := range []bool{false, true} {
		c := testConfig()
		c.RunsRoot = t.TempDir()
		run := c.RunsRoot + "/job"
		put(t, run+"/src/tracked", "")
		put(t, run+"/commit", testSHA)
		put(t, run+"/log", "")
		status, err := BuildStatusScript(c, "job")
		if err != nil || strings.Contains(status, "kill") {
			t.Fatal("unsafe status", err)
		}
		command := `if { : >&8; } 2>/dev/null || { : >&9; } 2>/dev/null; then exit 99; fi; echo payload; exit 23`
		s, err := BuildStartScript(c, "job", testSHA, []string{command})
		if err != nil || strings.Contains(s, "kill") {
			t.Fatal("unsafe wrapper", err)
		}
		_, body, ok := strings.Cut(s, "<<'END_JOB'\n")
		body, _, end := strings.Cut(body, "\nEND_JOB\n")
		if !ok || !end {
			t.Fatal("missing wrapper")
		}
		// Make a missed EOF a bounded failure. Record a tick and the timer's
		// actual exit, even if the wrapper has gone away before wait.
		body = strings.Replace(body, "read -r -t 20", "read -r -t .05", 1)
		body = strings.Replace(body, "while :; do", "for i in {1..60}; do", 1)
		body = strings.Replace(body, "heartbeat || break", "heartbeat && echo tick >> \"$run/ticks\" || break", 1)
		body = strings.Replace(body, "  done\n)", "  done\n  echo $BASHPID > \"$run/timer\"\n  echo closed\n)", 1)
		want := 23
		if abrupt {
			body = strings.Replace(body, "set +e", "exec bash -c 'exit 42'", 1)
			want = 42
		} else {
			body = strings.Replace(body, "set +e", "sleep .2\nset +e", 1)
		}
		cmd := exec.Command("bash", "-c", body, "wrapper", run)
		before := time.Now()
		out, err := cmd.CombinedOutput()
		if code, _ := exitCodeOf(err); code != want || string(out) != "closed\n" || time.Since(before) >= 2*time.Second {
			t.Fatalf("abrupt=%t: wrapper %v, timer %q", abrupt, err, out)
		}
		b, rc := simulate(status)
		st := ParseStatus("job", b)
		if abrupt {
			reapFixture(t, run+"/timer", 0)
			if rc != 0 || st.State != StateDead {
				t.Fatal("lost wrapper", b, rc)
			}
		} else if ticks, err := os.ReadFile(run + "/ticks"); err != nil || len(ticks) == 0 ||
			rc != 0 || st.ExitCode == nil || *st.ExitCode != 23 || !strings.Contains(b, "payload") {
			t.Fatal("normal closure", err, b, rc)
		}
	}
}

// These serial tests deliberately outlive a submitting shell. Temporarily
// adopt its children here so the caller never inherits expected failures.
func adoptFixtures(t *testing.T) {
	t.Helper()
	const set, get = 36, 37 // PR_SET_CHILD_SUBREAPER, PR_GET_CHILD_SUBREAPER
	var previous int32
	if _, _, e := syscall.Syscall6(syscall.SYS_PRCTL, get, uintptr(unsafe.Pointer(&previous)), 0, 0, 0, 0); e != 0 {
		t.Fatal(e)
	}
	if previous != 0 {
		return
	}
	if _, _, e := syscall.Syscall6(syscall.SYS_PRCTL, set, 1, 0, 0, 0, 0); e != 0 {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if _, _, e := syscall.Syscall6(syscall.SYS_PRCTL, set, 0, 0, 0, 0, 0); e != 0 {
			t.Error(e)
		}
	})
}

// Wait only for this fixture's child. Publication can precede actual exit.
func reapFixture(t *testing.T, file string, want int) {
	t.Helper()
	raw, err := os.ReadFile(file)
	pid, parse := strconv.Atoi(strings.TrimSuffix(string(raw), "\n"))
	if err != nil || parse != nil || pid <= 1 || pid > 2147483647 {
		t.Fatalf("invalid %s: %q (%v)", filepath.Base(file), raw, err)
	}
	for range 100 {
		var status syscall.WaitStatus
		got, err := syscall.Wait4(pid, &status, syscall.WNOHANG, nil)
		if err == syscall.EINTR || err == nil && got == 0 {
			time.Sleep(30 * time.Millisecond)
			continue
		}
		if err != nil || got != pid || !status.Exited() || status.ExitStatus() != want {
			t.Fatalf("expected child %d exit %d, got %d status %v err %v", pid, want, got, status, err)
		}
		t.Logf("reaped adopted %s %d exit %d", filepath.Base(file), pid, status.ExitStatus())
		return
	}
	t.Fatalf("child %d did not exit", pid)
}

// Ensure even a fast failure happens after the submitting shell has exited.
const afterDisconnect = `for i in {1..300}; do if test -f ../released; then break; fi; sleep .01; done; test -f ../released || exit 2; `

func TestStartRaceAndSignal(t *testing.T) {
	c, sha := fixture(t)
	script, err := BuildStartScript(c, "job", sha, []string{afterDisconnect + "sleep 0.2; " + termCommand(t)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script, "mkdir -- ") {
		t.Error("missing exclusive mkdir")
	}
	adoptFixtures(t)
	codes := make(chan int, 2)
	for range 2 {
		go func() { _, rc := simulate(script); codes <- rc }()
	}
	a, b := <-codes, <-codes
	put(t, c.RunsRoot+"/job/released", "")
	t.Cleanup(func() { reapFixture(t, c.RunsRoot+"/job/pid", 143) })
	if !(a == 0 && b == 3 || a == 3 && b == 0) {
		t.Error("start codes", a, b)
	}
	for range 100 {
		if data, err := os.ReadFile(c.RunsRoot + "/job/exit"); err == nil {
			if string(data) != "143\n" {
				t.Error("signal", string(data))
			}
			if _, rc := simulate(script); rc != 3 {
				t.Error("reuse", rc)
			}
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Error("no exit after disconnect")
}

func TestSetupFailure(t *testing.T) {
	c, sha := fixture(t)
	// Simulate a failed metadata write without consuming disk.
	s, err := BuildStartScript(c, "job", sha, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	s = strings.ReplaceAll(s, "/commit", "/missing/commit")
	if _, rc := simulate(s); rc == 0 {
		t.Error("ignored write failure")
	}
}

func TestInputRootLink(t *testing.T) {
	c, _ := fixture(t)
	dest := t.TempDir()
	if err := os.Symlink(dest, c.InputsRoot); err != nil {
		t.Fatal(err)
	}
	script, err := BuildInputsCommand(c)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", script)
	cmd.Stdin = bytes.NewReader(archiveBytes(t, "data/item"))
	if err := cmd.Run(); err == nil {
		t.Error("accepted input root link")
	}
	if _, err := os.Stat(filepath.Join(dest, "data/item")); !os.IsNotExist(err) {
		t.Error("outside write")
	}
}

func TestLogWriteFailure(t *testing.T) {
	c, sha := fixture(t)
	s, err := BuildStartScript(c, "full", sha, []string{afterDisconnect + "printf data"})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate ENOSPC only in the disposable job's log sink.
	old := "cat > \"$run/log\""
	if !strings.Contains(s, old) {
		t.Fatal("missing log sink")
	}
	s = strings.Replace(s, old, "cat > /dev/full", 1)
	adoptFixtures(t)
	if b, code := simulate(s); code != 0 {
		t.Fatal(b, code)
	}
	put(t, c.RunsRoot+"/full/released", "")
	t.Cleanup(func() { reapFixture(t, c.RunsRoot+"/full/pid", 1) })
	for range 100 {
		if data, err := os.ReadFile(c.RunsRoot + "/full/exit"); err == nil {
			if string(data) != "1\n" {
				t.Error("ignored disk error", string(data))
			}
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("missing exit")
}

func TestInputSyncAndCheckout(t *testing.T) {
	c, sha := fixture(t)
	script, err := BuildInputsCommand(c)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		cmd := exec.Command("bash", "-c", script)
		cmd.Stdin = bytes.NewReader(archiveBytes(t, "data/item", "tracked"))
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
	}
	s, err := BuildGateScript(c, sha, []string{"test \"$(cat data/item)\" = a && test \"$(cat tracked)\" = original && echo local > data/item"})
	if err != nil {
		t.Fatal(err)
	}
	if b, code := simulate(s); code != 0 {
		t.Fatal(b, code)
	}
	if b, err := os.ReadFile(c.InputsRoot + "/data/item"); err != nil || string(b) != "a" {
		t.Error("modified shared input", err)
	}
	if err := os.Symlink(t.TempDir(), c.InputsRoot+"/link"); err != nil {
		t.Fatal(err)
	}
	if _, code := simulate(s); code == 0 {
		t.Error("accepted nested input link")
	}
}
