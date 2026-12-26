package console

import (
	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/internal/testroom"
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
	"bge.invalid/engine/unstable/transport"
)

// A copy of this binary stands in for the explicitly selected executable.
// Communicate only a success marker and the disposable directory to the test.
func TestMain(m *testing.M) {
	if exe, err := os.Executable(); err == nil && filepath.Base(exe) == binaryName("fake-harness") {
		os.Exit(fakeHarness(filepath.Dir(exe)))
	}
	os.Exit(m.Run())
}

func binaryName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func fakeHarness(bin string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	match, seat := os.Getenv("BGE_MATCH"), os.Getenv("BGE_SEAT")
	dir, err := os.Getwd()
	if err != nil || len(os.Args) != 1 || os.Getenv("HOME") != dir || os.Getenv("PATH") != bin ||
		os.Getenv("CONSOLE_CANARY") != "" || !wire.ValidID(seat) || !wire.ValidID(match) {
		return 1
	}
	if runDemo(ctx, demoArgs(dir), strings.NewReader("stop"), io.Discard) != wire.ExitNotYours {
		return 2
	}
	call := func(r wire.Request) wire.Response { return transport.RoundTrip(ctx, r) }
	r := call(wire.Request{V: 1, Cmd: "table", Match: match, Seat: seat, Op: "status"})
	status, ok := r.Data.(wire.StatusData)
	if !ok || !status.Delegated || !status.Policy.Enabled || status.Policy.Level != "L0" {
		return 3
	}
	if call(wire.Request{V: 1, Cmd: "view", Match: match, Seat: "foreign"}).ExitCode() != wire.ExitNotYours ||
		call(wire.Request{V: 1, Cmd: "table", Match: match, Seat: seat, Op: "revoke",
			CommandID: "unauthorized_001"}).ExitCode() != wire.ExitNotYours {
		return 4
	}
	if !call(wire.Request{V: 1, Cmd: "view", Match: match, Seat: seat}).OK {
		return 5
	}
	if match == "m1" {
		finish := wire.Request{V: 1, Cmd: "commit", Match: match, Seat: seat, Basis: "p1@1",
			CommandID: "agent_finish_001", Action: &wire.Action{Kind: "finish",
				Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}}}
		if !call(finish).OK {
			return 6
		}
	}
	if os.WriteFile(filepath.Join(bin, "ready-"+seat), []byte(dir), 0600) != nil {
		return 7
	}
	<-ctx.Done() // stay in the foreground until retired
	return 8
}

func installStandIn(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv("CONSOLE_CANARY", "must-be-filtered")
	bin := filepath.Join(t.TempDir(), "operator's tools $[x]")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	harness := filepath.Join(bin, binaryName("fake-harness"))
	out, err := os.OpenFile(harness, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(out, in)
	if out.Close() != nil || err != nil {
		t.Fatal("cannot install local stand-in")
	}
	bge := filepath.Join(bin, binaryName("bge"))
	if err := os.Link(harness, bge); err != nil {
		t.Fatal(err)
	}
	return bge, harness
}

func standInReady(t *testing.T, exe, seat string) string {
	t.Helper()
	end := time.Now().Add(10 * time.Second)
	for time.Now().Before(end) {
		data, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "ready-"+seat))
		if err == nil && filepath.IsAbs(string(data)) {
			return string(data)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("delegate did not confirm authorized view and restricted role")
	return ""
}

func TestDelegateFinishAndHandback(t *testing.T) {
	bge, harness := installStandIn(t)
	root := t.TempDir()
	args := append(demoArgs(root)[:6:6], "--agent", "A", "--launcher", harness)
	var p plan
	if code := p.parse(args, bge, demo.Game()); code != "" {
		t.Fatal(code)
	}
	var child string
	out := writerFunc(func(chunk string) error {
		if strings.Contains(chunk, " play ") || strings.Contains(chunk, "BGE_ENDPOINT") ||
			strings.Contains(chunk, "grant") || strings.Contains(chunk, harness) {
			t.Fatal("delegate internals in console")
		}
		if strings.Contains(chunk, "Operator ready") {
			if !strings.Contains(chunk, "L0") || !strings.Contains(chunk, "restores any policy") {
				t.Fatal("agent handoff omitted delegation policy")
			}
			child = standInReady(t, harness, "A")
		}
		return nil
	})
	if code := p.run(t.Context(), strings.NewReader("status\nstop\n"), out); code != "" || child == "" {
		t.Fatalf("delegate run failed %s", code)
	}
	if _, err := os.Stat(child); !os.IsNotExist(err) {
		t.Fatal("harness was not reaped")
	}
	verified := false
	check := writerFunc(func(chunk string) error {
		if !strings.Contains(chunk, "Resumed") {
			return nil
		}
		addr := endpoint(t, humanDir(t, chunk))
		c, err := transport.Dial(t.Context(), addr)
		if err != nil {
			t.Fatal("missing fresh principal")
		}
		defer c.Close()
		r := c.Call(t.Context(), wire.Request{V: 1, Cmd: "table", Match: "m1", Seat: "A", Op: "status"})
		data, ok := r.Data.(wire.StatusData)
		if !ok || r.Rev != 2 || data.Delegated || data.Policy.Enabled || data.Policy.Level != "L2" {
			t.Fatal("delegate finish or prior policy lost")
		}
		verified = true
		return nil
	})
	if runDemo(t.Context(), demoArgs(root), strings.NewReader(""), check) != 0 || !verified {
		t.Fatal("could not hand back seat")
	}
}

func TestMixedRosterRollback(t *testing.T) {
	bge, harness := installStandIn(t)
	root := t.TempDir()
	// Five human seats and two delegates share the stationary test room.
	config := testFile(t, root, "lab.json", `{"scenario":"stationary","seats":["A","B","C","D","E","F","G"],"variants":{}}`)
	args := []string{"--store", filepath.Join(root, "store"), "-m", "lab", "--game", "ROOM", "--config", config,
		"--human", "B", "--agent", "F", "--human", "A", "--agent", "G", "--launcher", harness,
		"--human", "D", "--human", "C", "--human", "E"}
	var p plan
	if code := p.parse(args, bge, testroom.Game()); code != "" {
		t.Fatal(code)
	}
	var dirs = map[string]string{}
	var children []string
	var warned bool
	broken := writerFunc(func(chunk string) error {
		if strings.Contains(chunk, "uncertified") {
			warned = true
			return nil
		}
		if !warned {
			t.Fatal("missing uncertified title warning")
		}
		for _, line := range strings.Split(chunk, "\n") {
			if !strings.Contains(line, " play ") {
				continue
			}
			// Workdir comes before the quoted executable with an apostrophe.
			dir := strings.Split(line, "'")[1]
			addr := endpoint(t, dir)
			if _, duplicate := dirs[dir]; duplicate {
				t.Fatal("shared working directory")
			}
			for _, prior := range dirs {
				if addr == prior {
					t.Fatal("shared human relay")
				}
			}
			dirs[dir] = addr
		}
		for _, seat := range []string{"F", "G"} {
			children = append(children, standInReady(t, harness, seat))
		}
		return errors.New("operator output lost")
	})
	if code := p.run(t.Context(), strings.NewReader(""), broken); code != "INTERNAL" || len(dirs) != 5 ||
		len(children) != 2 || children[0] == children[1] {
		t.Fatalf("expected a complete mixed roster and output failure, got %s", code)
	}
	for dir, address := range dirs {
		assertRetired(t, dir, address)
	}
	for _, dir := range children {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatal("harness survived failure")
		}
	}
	// Simulate a missing executable after validation but before Bind.
	if err := os.Remove(harness); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	if code := p.run(t.Context(), strings.NewReader(""), &output); code == "" || strings.Contains(output.String(), " play ") {
		t.Fatal("failed launch exposed human bindings")
	}
	// The confirmed creation remains resumable under a fresh lock.
	for seat := range p.roles {
		p.roles[seat] = "principal"
	}
	output.Reset()
	if code := p.run(t.Context(), strings.NewReader("stop"), &output); code != "" ||
		!strings.Contains(output.String(), "Resumed") || strings.Count(output.String(), " play ") != 7 {
		t.Fatalf("restart failed %s", code)
	}
}
