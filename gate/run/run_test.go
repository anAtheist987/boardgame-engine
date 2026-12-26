package run

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Re-exec this native test binary so the suite also runs on a machine
// without a compiler. No shell, external command or application is needed.
func TestMain(m *testing.M) {
	a := os.Args[1:]
	if len(a) > 0 {
		switch a[0] {
		case "submit":
			if makeRoot(a[1]) != nil {
				os.Exit(10)
			}
			// Hold the launch lock until exit. The worker cannot ACK early.
			release, err := lock(a[1])
			if err != nil {
				os.Exit(11)
			}
			defer release()
			p := Plan{ID: "submit", Units: []Unit{{ID: "first", Argv: []string{os.Args[0], "fixture", "sleep", "150ms"}, Timeout: 10 * time.Second}}}
			if _, err = start(a[1], p, os.Args[0]); err != nil {
				os.Exit(12)
			}
			os.Exit(17)
		case "work-window":
			from, _ := strconv.Atoi(a[3])
			limit, _ := strconv.Atoi(a[4])
			if WorkWindow(context.Background(), a[1], a[2], from, limit) != nil {
				os.Exit(1)
			}
			os.Exit(0)
		case "work":
			if Work(context.Background(), a[1], a[2]) != nil {
				os.Exit(1)
			}
			os.Exit(0)
		case "guard":
			if testGuard(a[1:]) != nil {
				os.Exit(1)
			}
			os.Exit(0)
		case "fixture":
			os.Exit(fixture(a[1:]))
		}
	}
	os.Exit(m.Run())
}
func fixture(a []string) int {
	if !filepath.IsAbs(os.Getenv("GATERUN_STOP")) || os.Getenv("GOMAXPROCS") != "4" || os.Getenv("GOPROXY") != "off" || os.Getenv("AMBIENT_TEST") != "" || hasConsole() {
		return 10
	}
	switch a[0] {
	case "fail":
		fmt.Fprintln(os.Stdout, "category=campaign_stopped")
		return 3
	case "fork", "tree":
		c := Command(context.Background(), os.Args[0], "fixture", "sleep", "30s")
		c.Env = os.Environ()
		if c.Start() != nil {
			return 11
		}
		birth, err := process(c.Process.Pid)
		if err != nil || birth == "" || save("descendant", identity{c.Process.Pid, birth}) != nil {
			return 12
		}
		if a[0] == "fork" {
			return 0
		}
	case "count":
		f, err := os.OpenFile(a[2], os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
		if err != nil {
			return 13
		}
		if _, err = f.WriteString("x"); err != nil || f.Close() != nil {
			return 14
		}
	case "noise":
		fmt.Fprintln(os.Stderr, strings.Repeat("z", 65536))
		fmt.Fprintln(os.Stdout, strings.Repeat("z", 65536)+"\ncategory=campaign_stopped")
	case "wait", "lost":
		birth, err := process(os.Getpid())
		if err != nil || birth == "" || save("ready", identity{os.Getpid(), birth}) != nil {
			return 15
		}
	}
	d, _ := time.ParseDuration(a[1])
	time.Sleep(d)
	fmt.Fprintln(os.Stdout, a[0])
	return 0
}
func plan(t *testing.T, n int, d string) Plan {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	p := Plan{ID: "example"}
	for i := 0; i < n; i++ {
		p.Units = append(p.Units, Unit{ID: strconv.Itoa(i), Argv: []string{exe, "fixture", "sleep", d}, Timeout: 45 * time.Second})
	}
	return p
}
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func refused(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("accepted invalid state")
	}
}
func root(t *testing.T) string {
	dir := join(t.TempDir(), "run with spaces")
	t.Cleanup(func() {
		// Directory-only fixtures never submit a worker.
		if !exists(join(dir, "current")) {
			return
		}
		st, err := Status(dir)
		if err == nil && !st.Closed && st.PID > 0 {
			_ = Kill(dir)
			until(t, func() bool { st, _ := Status(dir); return st.Closed })
		}
	})
	return dir
}
func until(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("deadline")
}
func status(t *testing.T, dir string) State {
	t.Helper()
	st, err := Status(dir)
	must(t, err)
	return st
}
func await(t *testing.T, dir, want string) State {
	t.Helper()
	var st State
	until(t, func() bool {
		st = status(t, dir)
		if st.Closed && st.Status != want {
			// Failed status can short-circuit before reading the pulse. Save
			// the actual reason and age before temporary fixture cleanup.
			if s, e := open(dir); e == nil && validToken(s.j.Token) {
				var reason string
				var p beat
				_ = loadUntil(s.path("FAILED"), &reason, time.Time{})
				if loadUntil(s.attempt("heartbeat"), &p, time.Time{}) == nil {
					t.Logf("journal=%s latch=%q pulse=%d age=%v", s.j.Status, reason, p.Counter, time.Since(p.Wall))
				} else {
					t.Logf("journal=%s latch=%q pulse unavailable", s.j.Status, reason)
				}
			}
			t.Fatalf("unexpected state %+v, want %s", st, want)
		}
		return st.Closed
	})
	if want != Done {
		_, err := Verify(dir)
		refused(t, err)
	}
	return st
}
func launched(t *testing.T, dir string, p Plan) *store {
	t.Helper()
	must(t, Start(dir, p, Options{}))
	s, err := open(dir)
	must(t, err)
	return s
}
func TestPlan(t *testing.T) {
	p := plan(t, 2, "0s")
	exe := p.Units[0].Argv[0]
	for _, change := range []func(*Plan){
		func(p *Plan) { p.ID = "" },
		func(p *Plan) { p.Units = nil },
		func(p *Plan) { p.Units[1].ID = p.Units[0].ID },
		func(p *Plan) { p.Units[0].Argv[0] = "../other" },
		func(p *Plan) { p.Units[0].Timeout = 0 },
		func(p *Plan) { p.Units[0].Env = []string{"gaterun_stop=shadow"} },
		func(p *Plan) { p.Units[0].Env = []string{"X=1", "X=2"} },
		func(p *Plan) { p.Inputs = []Input{{exe, "wrong"}} },
	} {
		p := plan(t, 2, "0s")
		change(&p)
		_, err := pin(p, exe)
		refused(t, err)
	}
	// IDs are data only, even when they look like paths or reserved names.
	p.Units[0].ID = "../nul"
	_, err := pin(p, exe)
	must(t, err)
}
func TestPulse(t *testing.T) {
	dir := root(t)
	must(t, makeRoot(dir))
	path := join(dir, "pulse")
	now := time.Now()
	h := heartbeat{path, now, beat{"test", 5, now.UTC()}}
	must(t, save(path, h.pulse))
	must(t, h.tick(now.Add(time.Second)))
	refused(t, h.tick(now.Add(2*ttl)))
	refused(t, h.tick(now))
	var got beat
	must(t, load(path, &got))
	if got.Counter != 6 {
		t.Fatal("missed pulse advanced")
	}
}

func TestPulseDuringVerification(t *testing.T) {
	dir := root(t)
	must(t, makeRoot(dir))
	now := time.Now()
	h := heartbeat{join(dir, "pulse"), now, beat{"test", 1, now.UTC()}}
	must(t, save(h.path, h.pulse))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := make(chan struct{})
	result := make(chan error, 1)
	go h.run(stop, result, cancel)
	select {
	case <-ctx.Done():
		t.Fatal("pulse interrupted")
	case <-time.After(ttl + 2*time.Second):
	}
	var active beat
	must(t, load(h.path, &active))
	close(stop)
	select {
	case err := <-result:
		must(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("pulse failed to close")
	}
	if active.Counter <= 1 || time.Since(active.Wall) > ttl || h.pulse.Counter <= active.Counter {
		t.Fatal("missed closing pulse")
	}
}
func TestDetachedResume(t *testing.T) {
	t.Setenv("AMBIENT_TEST", "must not leak")
	dir, other := root(t), root(t)
	count := join(t.TempDir(), "count")
	p := plan(t, 4, "300ms")
	p.Units[0].Argv[2] = "count"
	p.Units[0].Argv = append(p.Units[0].Argv, count)
	s := launched(t, dir, p)
	refused(t, Start(dir, p, Options{}))
	until(t, func() bool { return status(t, dir).Completed >= 1 })
	started := time.Now()
	r, err := Stop(dir, 8*time.Second)
	t.Logf("stop after %v result=%+v err=%v", time.Since(started), r, err)
	must(t, err)
	if !r.Closed || !r.Acknowledged {
		t.Fatalf("stop %+v", r)
	}
	before := await(t, dir, Stopped)
	if before.Completed < 1 || before.Completed >= 4 {
		t.Fatal(before)
	}
	if !exists(s.attempt("stop")) || !exists(s.attempt("ack")) {
		t.Fatal("no portable markers")
	}
	resumed := launched(t, dir, p)
	if resumed.j.Token == s.j.Token || exists(resumed.attempt("stop")) {
		t.Fatal("attempt reuse")
	}
	await(t, dir, Done)
	got, err := Verify(dir)
	must(t, err)
	b, err := os.ReadFile(count)
	must(t, err)
	if string(b) != "x" {
		t.Fatal("sealed unit repeated")
	}
	launched(t, other, p)
	await(t, other, Done)
	want, err := Verify(other)
	must(t, err)
	if got != want || got.Count != 4 {
		t.Fatal("different seal after resume")
	}
}

func TestDetachedSubmitter(t *testing.T) {
	expectExit := armAdoption(t)
	dir := root(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	exe, err := os.Executable()
	must(t, err)
	c := Command(ctx, exe, "submit", dir)
	if err := c.Run(); err == nil || c.ProcessState == nil || c.ProcessState.ExitCode() != 17 {
		t.Fatalf("submission: %v", err)
	}
	st := await(t, dir, Done)
	expectExit(st.PID, "worker", 0)
	_, err = Verify(dir)
	must(t, err)
}

func TestDetachedUnfinished(t *testing.T) {
	loseWorker := armWorkerLoss(t)
	dir := root(t)
	p := plan(t, 2, "0s")
	count := join(t.TempDir(), "count")
	p.Units[0].Argv[2] = "count"
	p.Units[0].Argv = append(p.Units[0].Argv, count)
	p.Units[1].Argv[2] = "wait"
	p.Units[1].Argv[3] = "1500ms"
	s := launched(t, dir, p)
	until(t, func() bool { return exists(s.path("ready")) })
	must(t, loseWorker(s))
	if st := await(t, dir, Failed); st.Completed != 1 {
		t.Fatal(st)
	}
	refused(t, Start(dir, p, Options{}))
	_, err := Clear(dir, "reviewed abrupt loss")
	must(t, err)
	fresh := launched(t, dir, p)
	await(t, dir, Done)
	b, err := os.ReadFile(count)
	must(t, err)
	if string(b) != "x" || !exists(s.unit(0)) || exists(s.unit(1)) || !exists(fresh.unit(1)) {
		t.Fatal("wrong restart boundary")
	}
}

func TestDetachedInputs(t *testing.T) {
	dir := root(t)
	path := join(t.TempDir(), "input")
	must(t, os.WriteFile(path, []byte("a"), 0600))
	p := plan(t, 2, "100ms")
	p.Inputs = []Input{{Path: path}}
	launched(t, dir, p)
	await(t, dir, Done)
	must(t, os.WriteFile(path, []byte("b"), 0600))
	_, err := Verify(dir)
	refused(t, err)
	must(t, os.WriteFile(path, []byte("a"), 0600))
	await(t, dir, Failed)
}

func TestDetachedClear(t *testing.T) {
	dir := root(t)
	p := plan(t, 2, "200ms")
	s := launched(t, dir, p)
	_, err := Stop(dir, 5*time.Second)
	must(t, err)
	p.Units[0].Env = []string{"X=1"}
	refused(t, Start(dir, p, Options{}))
	p.Units[0].Env = nil
	refused(t, Start(dir, p, Options{}))
	await(t, dir, Failed)
	_, err = Clear(dir, " ")
	refused(t, err)
	n, err := Clear(dir, "operator reviewed mismatch")
	must(t, err)
	if n != 2 || !exists(s.path("FAILED")) {
		t.Fatal("lost generation")
	}
	fresh := launched(t, dir, p)
	if fresh.gen.Reason != "operator reviewed mismatch" {
		t.Fatal("missing reason")
	}
	await(t, dir, Done)
	_, err = Verify(dir)
	must(t, err)
	_, err = Clear(dir, "again")
	refused(t, err)
}

func TestDetachedTamper(t *testing.T) {
	for _, name := range []string{"unit", "pid", "done", "heartbeat", "log", "stderr", "time", "stop", "ack", "plan", "state"} {
		t.Run(name, func(t *testing.T) {
			// Each independent missing-file control now observes the full
			// liveness interval. Do not serialize those intervals.
			t.Parallel()
			dir := root(t)
			p := plan(t, 1, "20ms")
			if name == "stop" || name == "ack" {
				p = plan(t, 2, "200ms")
			}
			s := launched(t, dir, p)
			if len(p.Units) > 1 {
				_, err := Stop(dir, 5*time.Second)
				if err != nil && err != errStopTimeout {
					t.Fatal(err)
				}
				// A worker can still be syncing or exiting. Closed Stopped
				// revalidates both token-bound markers before we remove one.
				await(t, dir, Stopped)
			} else {
				await(t, dir, Done)
			}
			path := s.attempt(name)
			switch name {
			case "unit":
				path = s.unit(0)
			case "time":
				path = s.attempt("done")
			case "plan":
				path = join(dir, "plan")
			case "state":
				path = s.path("state")
			}
			old, err := os.ReadFile(path)
			must(t, err)
			if name == "time" {
				var end terminal
				must(t, load(path, &end))
				end.End = end.Pulse.Wall.Add(2 * ttl)
				must(t, save(path, end))
			} else if name == "unit" {
				must(t, os.WriteFile(path, []byte("other"), 0600))
			} else {
				must(t, os.Remove(path))
			}
			_, err = Verify(dir)
			refused(t, err)
			if !exists(s.path("FAILED")) {
				t.Fatal("no durable latch")
			}
			must(t, os.WriteFile(path, old, 0600))
			await(t, dir, Failed)
			refused(t, Start(dir, p, Options{}))
		})
	}
}
func TestDetachedPID(t *testing.T) {
	dir := root(t)
	p := plan(t, 1, "1s")
	s := launched(t, dir, p)
	stale := s.j.Worker
	stale.Birth += "0"
	must(t, save(s.attempt("pid"), stale))
	if status(t, dir).Status != Failed {
		t.Fatal("accepted recycled PID")
	}
	_, err := Stop(dir, time.Second)
	refused(t, err)
	refused(t, Kill(dir))
	if exists(s.attempt("stop")) {
		t.Fatal("targeted wrong identity")
	}
	must(t, save(s.attempt("pid"), s.j.Worker))
	await(t, dir, Failed)
}

func TestDetachedFailures(t *testing.T) {
	for _, mode := range []string{"fail", "timeout", "fork", "tree", "ignores", "stalled", "lost"} {
		t.Run(mode, func(t *testing.T) {
			dir := root(t)
			p := plan(t, 1, "30s")
			p.Units[0].Argv[2] = mode
			if mode == "timeout" {
				p.Units[0].Timeout = 150 * time.Millisecond
			}
			if mode == "ignores" {
				p.Units[0].Argv[2] = "wait"
			}
			var loseWorker func(*store) error
			if mode == "lost" || mode == "tree" {
				loseWorker = armWorkerLoss(t)
			}
			// A fast failure may race readiness. The durable state must agree.
			err := Start(dir, p, Options{})
			if err != nil && (err != failed || loseWorker != nil) {
				t.Fatal(err)
			}
			s, err := open(dir)
			must(t, err)
			marker := "descendant"
			if mode == "lost" || mode == "ignores" {
				marker = "ready"
			}
			var active identity
			switch mode {
			case "stalled":
				path := s.attempt("heartbeat")
				var b beat
				must(t, load(path, &b))
				b.Wall = time.Now().UTC().Add(-2 * ttl)
				must(t, save(path, b))
				if status(t, dir).Status != Stalled {
					t.Fatal("stale heartbeat accepted")
				}
			case "ignores":
				until(t, func() bool { return exists(s.path(marker)) })
				r, err := Stop(dir, 100*time.Millisecond)
				if err != errStopTimeout {
					t.Fatalf("expected stop timeout, got %v", err)
				}
				if r.Closed || r.Acknowledged || status(t, dir).Status != Running {
					t.Fatal("stop killed or invented ack")
				}
				must(t, Kill(dir))
			case "lost", "tree":
				// Start confirms the worker pulse. A marker from inside the
				// unit also proves the guard admitted it before worker loss.
				until(t, func() bool { return exists(s.path(marker)) })
				must(t, load(s.path(marker), &active))
				if !validIdentity(active) || active == s.j.Worker {
					t.Fatal("invalid fixture identity")
				}
				birth, err := process(active.PID)
				must(t, err)
				if birth != active.Birth {
					t.Fatal("fixture exited before worker loss")
				}
				must(t, loseWorker(s))
			}
			await(t, dir, Failed)
			if mode == "fork" || mode == "ignores" || loseWorker != nil {
				var child identity
				must(t, load(s.path(marker), &child))
				if loseWorker != nil && child != active {
					t.Fatal("fixture identity changed during worker loss")
				}
				got, err := process(child.PID)
				must(t, err)
				if got == child.Birth {
					t.Fatal("surviving unit or grandchild")
				}
			}
			refused(t, Start(dir, p, Options{}))
		})
	}
}
func TestDetachedNoise(t *testing.T) {
	dir := root(t)
	p := plan(t, 1, "0s")
	p.Units[0].Argv[2] = "noise"
	s := launched(t, dir, p)
	await(t, dir, Done)
	b, err := os.ReadFile(s.attempt("log"))
	must(t, err)
	if len(b) > 80 || !strings.HasPrefix(string(b), "unit=0 ms=") {
		t.Fatal("raw output in lifecycle log")
	}
}
