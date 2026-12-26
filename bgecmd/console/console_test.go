package console

import (
	"bge.invalid/engine/examples/demo"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/transport"
)

func runDemo(ctx context.Context, args []string, in io.Reader, out io.Writer) int {
	return Run(ctx, args, in, out, demo.Game())
}

const demoConfig = `{"scenario":"single","seats":["A"],"variants":{}}`

func testFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func demoArgs(dir string) []string {
	return []string{"--store", filepath.Join(dir, "store"), "-m", "m1", "--game", "DEMO", "--human", "A"}
}

func TestUsageBeforeStore(t *testing.T) {
	dir := t.TempDir()
	args := demoArgs(dir)
	var out strings.Builder
	if runDemo(t.Context(), []string{"--help"}, nil, &out) != 0 || !strings.Contains(out.String(), "--agent") {
		t.Fatal("missing local help")
	}
	for _, hint := range []string{"private --store", "outside Git", "Keep this terminal open", "PowerShell", "progress survives stop", "L0", "restores any policy"} {
		if !strings.Contains(out.String(), hint) {
			t.Errorf("help missing %q", hint)
		}
	}
	check := func(args []string, want int) {
		t.Helper()
		out.Reset()
		if got := runDemo(t.Context(), args, strings.NewReader(""), &out); got != want {
			t.Errorf("exit %d, want %d", got, want)
		}
		if strings.Contains(out.String(), "private-canary") {
			t.Error("diagnostic echoed input")
		}
		if _, err := os.Lstat(filepath.Join(dir, "store")); !os.IsNotExist(err) {
			t.Fatal("invalid invocation touched store")
		}
	}
	for _, extra := range [][]string{
		{"--ttl"}, {"--ttl", "0s"}, {"--ttl", "-1m"}, {"--ttl", "1"}, {"--ttl", "1h", "--ttl", "2h"},
		{"--agent", "A"}, {"--human", "A"}, {"--human", "B"}, {"--human", "../private-canary"},
		{"--store", dir}, {"--launcher", "fake"}, {"--role", "principal"}, {"--config", dir},
		{"-m", "m2"}, {"--game", "DEMO"}, {"--config", "missing-private-canary"},
	} {
		check(append(args, extra...), wire.ExitUsage)
	}
	check(args[:6], wire.ExitUsage)
	check(append(args[:6:6], "--agent", "A"), wire.ExitUsage)
	check(append(args[:6:6], "--agent", "A", "--launcher", "relative.exe"), wire.ExitUsage)
	check(append(args[:6:6], "--agent", "A", "--launcher", dir), wire.ExitUsage)
	for _, i := range []int{3, 5, 7} {
		invalid := append([]string(nil), args...)
		invalid[i] = "a;private-canary"
		check(invalid, wire.ExitUsage)
	}
	for _, body := range []string{
		"", "null", "{}", demoConfig + "{}", "\ufeff" + demoConfig, strings.Repeat(" ", wire.MaxRequestBytes+1),
		`{"scenario":"single","seats":["A","A"],"variants":{}}`,
		`{"scenario":"single","seats":["A","B"],"variants":{}}`,
		`{"scenario":"single","seats":["B"],"variants":{}}`,
		`{"scenario":"single","seats":["A"],"variants":null}`,
		`{"scenario":"single","seats":["A"],"variants":{"bad":-0}}`,
		`{"scenario":"single","seats":["A"],"variants":{},"private-canary":true}`,
		`{"scenario":"single","seats":["A"],"se\u0061ts":["A"],"variants":{}}`,
		`{"scenario":"private-canary","seats":["A"],"variants":{}}`,
	} {
		path := testFile(t, dir, "config.json", body)
		check(append(args, "--config", path), wire.ExitUsage)
	}
	cfg := testFile(t, dir, "config.json", demoConfig)
	check(append(args, "--config", cfg, "--human", "B"), wire.ExitUsage)
	other := append([]string(nil), args...)
	other[5] = "UNKNOWN"
	check(append(other, "--config", cfg), wire.ExitRejected)
}

func TestSeatCannotOperate(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	denied := func() {
		t.Helper()
		if runDemo(t.Context(), demoArgs(dir), strings.NewReader("stop\n"), io.Discard) != wire.ExitNotYours {
			t.Fatal("seat entered operator mode")
		}
	}
	for _, name := range []string{"BGE_ENDPOINT", "BGE_MATCH", "BGE_SEAT"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "")
			denied()
		})
	}
	testFile(t, dir, ".bge-seat", "bad binding\n")
	denied()
	if _, err := os.Stat(filepath.Join(dir, "store")); !os.IsNotExist(err) {
		t.Fatal("bound shell created store")
	}
}

type writerFunc func(string) error

func (write writerFunc) Write(p []byte) (int, error) {
	if err := write(string(p)); err != nil {
		return 0, err
	}
	return len(p), nil
}

func humanDir(t *testing.T, text string) string {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, " play -m ") {
			// Test roots have no embedded quote. The first literal is the
			// directory on both platforms.
			parts := strings.Split(line, "'")
			if len(parts) >= 5 && filepath.IsAbs(parts[1]) && filepath.IsAbs(parts[3]) {
				return parts[1]
			}
		}
	}
	t.Fatal("missing literal play line")
	return ""
}

func endpoint(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, ".bge-seat")
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 || data[len(data)-1] != '\n' || strings.Count(string(data), "\n") != 1 {
		t.Fatal("missing single-line binding")
	}
	if runtime.GOOS != "windows" {
		for _, name := range []string{dir, path} {
			if st, err := os.Stat(name); err != nil || st.Mode().Perm()&0077 != 0 {
				t.Fatal("seat binding is not private")
			}
		}
	}
	return strings.TrimSpace(string(data))
}

func assertRetired(t *testing.T, dir, address string) {
	t.Helper()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("human workdir survived shutdown")
	}
	assertRelayClosed(t, address)
}

func assertRelayClosed(t *testing.T, address string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if conn, err := transport.Dial(ctx, address); err == nil {
		conn.Close()
		t.Fatal("retired relay accepted connection")
	}
}

func TestStopPreservesHumanActionFile(t *testing.T) {
	const action = `{"kind":"finish","path":[{"name":"kind","ids":["finish"]}]}`
	var work, address, file string
	out := writerFunc(func(chunk string) error {
		if strings.Contains(chunk, "Operator ready") {
			shell := "POSIX shell"
			if runtime.GOOS == "windows" {
				shell = "PowerShell"
			}
			for _, hint := range []string{shell, "Keep this terminal open", "private and outside Git", "progress survives stop", "status"} {
				if !strings.Contains(chunk, hint) {
					t.Errorf("handoff missing %q", hint)
				}
			}
			if strings.Count(chunk, " play -m m1 -s A") != 1 {
				t.Error("expected a single play command")
			}
			work = humanDir(t, chunk)
			address = endpoint(t, work)
			file = testFile(t, work, "action.json", action)
			t.Cleanup(func() {
				os.Remove(file)
				os.Remove(work)
			})
		}
		return nil
	})
	if exit := runDemo(t.Context(), demoArgs(t.TempDir()), strings.NewReader("stop\n"), out); exit != 0 {
		t.Errorf("stop with a saved action returned exit %d", exit)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != action {
		t.Fatal("saved action was removed or changed")
	}
	if _, err := os.Lstat(filepath.Join(work, ".bge-seat")); !os.IsNotExist(err) {
		t.Fatal("seat binding remained after stop")
	}
	assertRelayClosed(t, address)
}

func TestCleanupReportsBindingFailure(t *testing.T) {
	// A nonempty directory at the reserved binding path must still fail.
	b := binding{dir: t.TempDir()}
	path := filepath.Join(b.dir, ".bge-seat")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	saved := testFile(t, path, "keep.json", "{}")
	if err := b.remove(); err == nil {
		t.Fatal("binding removal failure was ignored")
	}
	if _, err := os.Stat(saved); err != nil {
		t.Fatal("cleanup removed user data")
	}
}

func TestCleanupReportsLockedWorkdir(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows denies removal while this handle is open")
	}
	b := binding{dir: t.TempDir()}
	path := testFile(t, b.dir, ".bge-seat", "test")
	locked, err := os.Open(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Close()
	if err := b.remove(); err == nil {
		t.Fatal("workdir access failure was ignored")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("binding was not retired before workdir cleanup")
	}
}

func TestPrincipalRestart(t *testing.T) {
	dir := t.TempDir()
	var previous string
	for _, resume := range []bool{false, true} {
		args := demoArgs(dir)
		input := "private-canary\nstatus\r\nstop\n"
		want := "Created DEMO"
		if resume {
			input = "status\n" // EOF
			want = "Resumed DEMO"
			args = append(args, "--config", testFile(t, dir, "demo.json", demoConfig))
		}
		var work, address, text string
		out := writerFunc(func(chunk string) error {
			text += chunk
			if !strings.Contains(chunk, "Operator ready") {
				return nil
			}
			work = humanDir(t, chunk)
			address = endpoint(t, work)
			if address == previous || strings.Contains(chunk, address) || strings.Contains(chunk, "grant") {
				t.Fatal("reused or disclosed binding")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			if competing, err := host.Open(ctx, args[1]); err == nil {
				competing.Close()
				t.Fatal("store lock missing")
			} else if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("unexpected lock failure")
			}
			c, err := transport.Dial(t.Context(), address)
			if err != nil {
				t.Fatal("principal relay unavailable")
			}
			defer c.Close()
			call := func(req wire.Request) wire.Response { return c.Call(t.Context(), req) }
			for _, r := range []wire.Request{
				{V: 1, Cmd: "view", Match: "m1", Seat: "B"},
				{V: 1, Cmd: "view", Match: "m2", Seat: "A"},
				{V: 1, Cmd: "new", Match: "m1", Seat: "A", Game: "DEMO", CommandID: "cannot_create_01",
					Config: &wire.Config{Scenario: "single", Seats: []string{"A"}, Variants: wire.Fields{}}},
			} {
				if call(r).ExitCode() != wire.ExitNotYours {
					t.Fatal("principal escaped binding or retained creator powers")
				}
			}
			view := call(wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"})
			if !view.OK {
				t.Fatal("missing view")
			}
			if resume {
				if view.Rev != 2 || len(view.Now.Where) != 1 || view.Now.Where[0] != "terminal" {
					t.Fatal("resume lost confirmed finish")
				}
			} else {
				r := call(wire.Request{V: 1, Cmd: "commit", Match: "m1", Seat: "A", Basis: "p1@1",
					CommandID: "demo_finish_0001", Action: &wire.Action{Kind: "finish",
						Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}}})
				if !r.OK || r.Rev != 2 {
					t.Fatal("principal could not finish")
				}
			}
			return nil
		})
		if got := runDemo(t.Context(), args, strings.NewReader(input), out); got != 0 || work == "" ||
			!strings.Contains(text, want) || !strings.Contains(text, "A principal active") || strings.Contains(text, "private-canary") {
			t.Fatalf("unexpected lifecycle, exit %d, resume %t", got, resume)
		}
		assertRetired(t, work, address)
		previous = address
	}
}

func TestIdleShutdown(t *testing.T) {
	for _, reason := range []string{"cancel", "expiry", "read-error"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			input, pipe := io.Pipe()
			defer input.Close()
			defer pipe.Close()
			args := demoArgs(t.TempDir())
			if reason == "expiry" {
				args = append(args, "--ttl", "1s")
			}
			var work, address string
			out := writerFunc(func(chunk string) error {
				if strings.Contains(chunk, "Operator ready") {
					work = humanDir(t, chunk)
					address = endpoint(t, work)
					switch reason {
					case "cancel":
						cancel()
					case "read-error":
						pipe.CloseWithError(errors.New("private-canary"))
					}
				}
				if strings.Contains(chunk, "private-canary") {
					t.Fatal("input error escaped")
				}
				return nil
			})
			want := 0
			if reason == "read-error" {
				want = wire.ExitInternal
			}
			if got := runDemo(ctx, args, input, out); got != want || address == "" || ctx.Err() == context.DeadlineExceeded {
				t.Fatalf("idle shutdown failed with exit %d", got)
			}
			assertRetired(t, work, address)
		})
	}
}

func TestResumeRequiresSameConfig(t *testing.T) {
	args := demoArgs(t.TempDir())
	if runDemo(t.Context(), args, strings.NewReader("stop"), io.Discard) != 0 {
		t.Fatal("could not create DEMO")
	}
	args[7] = "B"
	var out strings.Builder
	if exit := runDemo(t.Context(), args, strings.NewReader("stop"), &out); exit == 0 || strings.Contains(out.String(), " play ") {
		t.Fatal("mismatched config bound a seat")
	}
	args[7] = "A"
	if runDemo(t.Context(), args, strings.NewReader("stop"), io.Discard) != 0 {
		t.Fatal("failed resume damaged original match")
	}
}

func TestPlayLiteral(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "seat's $x; $(echo x) [a]")
	exe := filepath.Join(dir, binaryName("bge"))
	b := binding{seat: "a:b", dir: dir}
	line := b.play("m.1", exe)
	var want string
	if runtime.GOOS == "windows" {
		want = "Push-Location -LiteralPath '" + strings.ReplaceAll(dir, "'", "''") +
			"' -ErrorAction Stop; try { & '" + strings.ReplaceAll(exe, "'", "''") + "' play -m m.1 -s a:b } finally { Pop-Location }"
	} else {
		want = "(cd '" + strings.ReplaceAll(dir, "'", "'\\''") + "' && '" +
			strings.ReplaceAll(exe, "'", "'\\''") + "' play -m m.1 -s a:b)"
	}
	if line != want || literalPath(dir+"\nx") || literalPath(dir+"’") {
		t.Fatal("play line did not protect literal paths")
	}
}
