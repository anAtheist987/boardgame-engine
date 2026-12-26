package turn

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/transport"
)

// ask runs one process-like invocation against the seat's private directory.
func ask(t *testing.T, h transport.Handler, seat, dir string, wait time.Duration, args ...string) (string, int) {
	t.Helper()
	var b strings.Builder
	code := Shell(t.Context(), h, ShellConfig{Match: "m1", Seat: seat, Dir: dir, Wait: wait}, args, &b)
	return b.String(), code
}

func has(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Fatalf("missing %q in\n%s", w, text)
		}
	}
}

func counted(h transport.Handler, n map[string]int) transport.Handler {
	return func(ctx context.Context, q wire.Request) wire.Response {
		n[q.Cmd]++
		return h(ctx, q)
	}
}

func TestShellDemo(t *testing.T) {
	f := setup(t, demo.Factory(), "A")["A"]
	dir, n := t.TempDir(), map[string]int{}
	h := counted(f.delegate, n)
	out, code := ask(t, h, "A", dir, 0)
	has(t, out, "decide p1@1", "1 finish", "->", "Run: bge turn do N")
	if code != 0 || n["commit"] != 0 {
		t.Fatal("reading wrote or failed", code, n)
	}
	out, code = ask(t, h, "A", dir, 0, "do", "1")
	has(t, out, "done: finish | receipt", "The game is over.")
	if code != 0 || n["commit"] != 1 {
		t.Fatal(code, n)
	}
	if out, code = ask(t, h, "A", dir, 0, "do", "1"); code == 0 || n["commit"] != 1 {
		t.Fatal("spent option accepted", out)
	}
	left, _ := filepath.Glob(filepath.Join(dir, MemoryName+"-*"))
	if len(left) != 0 {
		t.Fatal("temporary state left", left)
	}
}

// The write happens but its reply is lost, and the process then dies. Any
// later command resolves that write once and never sends another.
func TestShellLostReply(t *testing.T) {
	f := setup(t, demo.Factory(), "A")["A"]
	dir := t.TempDir()
	ask(t, f.delegate, "A", dir, 0)
	var ids []string
	lossy := func(ctx context.Context, q wire.Request) wire.Response {
		r := f.delegate(ctx, q)
		if q.Cmd == "commit" {
			ids = append(ids, q.CommandID)
			return wire.Failure("OUTCOME_UNKNOWN")
		}
		return r
	}
	out, code := ask(t, lossy, "A", dir, 0, "do", "1")
	has(t, out, "OUTCOME_UNKNOWN")
	if code == 0 {
		t.Fatal("uncertain write reported as success")
	}
	resolve := func(ctx context.Context, q wire.Request) wire.Response {
		if q.Cmd == "commit" {
			ids = append(ids, q.CommandID)
		}
		return f.delegate(ctx, q)
	}
	out, code = ask(t, resolve, "A", dir, 0)
	has(t, out, "already done: finish", "The game is over.")
	if code != 0 || len(slices.Compact(ids)) != 1 {
		t.Fatal("a second command was minted", len(ids))
	}
}

func TestShellTakeover(t *testing.T) {
	f := setup(t, demo.Factory(), "A")["A"]
	dir := t.TempDir()
	ask(t, f.delegate, "A", dir, 0)
	q := request("table", "A")
	q.Op, q.CommandID, q.Input = "activity", "takeover_command_01", "touch"
	must(t, f.principal, q)
	out, code := ask(t, f.delegate, "A", dir, 0, "do", "1")
	has(t, out, "Stop and ask the operator")
	raw, _ := os.ReadFile(filepath.Join(dir, MemoryName))
	var m memory
	if code == 0 || json.Unmarshal(raw, &m) != nil || len(m.Options) != 0 || len(m.Board) != 0 {
		t.Fatal("retired seat kept state")
	}
	if v := must(t, f.principal, request("view", "A")); slices.Equal(v.Now.Where, []string{"terminal"}) {
		t.Fatal("wrote after takeover")
	}
}

func TestShellState(t *testing.T) {
	f := setup(t, demo.Factory(), "A")["A"]
	dir := t.TempDir()
	if os.WriteFile(filepath.Join(dir, MemoryName), []byte("{"), 0600) != nil {
		t.Fatal("write")
	}
	out, code := ask(t, f.delegate, "A", dir, 0, "do", "1")
	if has(t, out, "STATE_UNREADABLE"); code == 0 {
		t.Fatal("used corrupt state")
	}
	for _, bad := range [][]string{{"do"}, {"do", "0"}, {"do", "01"}, {"do", "x"}, {"write", "1"}, {"board", "a", "b"}} {
		if _, code := ask(t, f.delegate, "A", t.TempDir(), 0, bad...); code == 0 {
			t.Fatal("accepted", bad)
		}
	}
	if out, code = ask(t, f.delegate, "A", t.TempDir(), 0, "do", "1"); code == 0 || !strings.Contains(out, "NO_OPTION") {
		t.Fatal("wrote an option never shown", out)
	}
}
