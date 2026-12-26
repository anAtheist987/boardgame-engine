package bgecmd

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/transport"
)

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) int {
	return Run(ctx, args, in, out, demo.Game())
}

func invoke(t *testing.T, cli, stdin string) (int, wire.Response) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	exit := run(ctx, strings.Fields(cli), strings.NewReader(stdin), &out)
	line := out.Bytes()
	if bytes.Count(line, []byte{'\n'}) != 1 || bytes.ContainsRune(line, '\r') || !bytes.HasSuffix(line, []byte{'\n'}) {
		t.Fatal("expected one LF-terminated line")
	}
	r, err := wire.DecodeResponse(line)
	if err != nil || r.ExitCode() != exit {
		t.Fatalf("invalid response or inconsistent exit %d", exit)
	}
	return exit, r
}

func TestLocal(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("BGE_ENDPOINT", "")
	var out bytes.Buffer
	if run(t.Context(), []string{"--help"}, nil, &out) != 0 || !strings.Contains(out.String(), "bge help developers") || strings.Count(out.String(), "\n") > 15 || strings.Contains(out.String(), "--json-stdin") {
		t.Fatal("expected short player help")
	}
	out.Reset()
	if run(t.Context(), []string{"help", "developers"}, nil, &out) != 0 || !strings.Contains(out.String(), "--json-stdin") {
		t.Fatal("help must work locally")
	}
	for _, tc := range []struct {
		cli, stdin, code string
		exit             int
	}{
		{"test-ctl --json-stdin", `{"v":1,"cmd":"test-ctl","op":"info"}`, "USAGE", 5},
		{"view -m m -s A", "", "NOT_YOURS", 4},
		{"undo -m m -s A --basis ctl.undo@2 --to 1", "", "MISSING_COMMAND_ID", 5},
		{"serve --store dir", "", "USAGE", 5},
		{"pilot -m m -s A", "", "NOT_YOURS", 4},
		{"pilot -m m -s A --count 0", "", "USAGE", 5},
		{"pilot --json-stdin", `{"v":1,"cmd":"view","match":"m","seat":"A"}`, "USAGE", 5},
	} {
		exit, r := invoke(t, tc.cli, tc.stdin)
		if exit != tc.exit || r.Reject == nil || r.Reject.Code != tc.code {
			t.Errorf("%s returned unexpected result, exit %d", tc.cli, exit)
		}
	}
}

func TestServe(t *testing.T) {
	t.Setenv("BGE_LANG", "en")
	dir := t.TempDir()
	t.Chdir(dir)
	addr := filepath.Join(dir, "host.sock")
	if runtime.GOOS == "windows" {
		addr = `\\.\pipe\bge-` + rand.Text()
	} else if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BGE_ENDPOINT", addr)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"serve", "--store", "store", "--endpoint", addr}, nil, io.Discard)
	}()
	defer func() {
		cancel()
		if exit := <-done; exit != 0 {
			t.Errorf("serve exit %d", exit)
		}
	}()
	for {
		exit, r := invoke(t, "doctor --json-stdin", `{"v":1,"cmd":"doctor"}`)
		if exit == 0 {
			break
		}
		if ctx.Err() != nil || r.Reject.Code != "INTERNAL" {
			t.Fatal("host did not become ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if exit, _ := invoke(t, "view -m m -s A", ""); exit != 4 {
		t.Fatal("unprovisioned host must deny seat access")
	}
	exit, r := invoke(t, "doctor --game DEMO", "")
	doctor, ok := r.Data.(wire.DoctorData)
	if exit != 0 || !ok || len(doctor.Checks) == 0 || !doctor.Checks[0].OK || doctor.Checks[0].ID != "registry" {
		t.Fatal("serve did not register DEMO")
	}
	var human bytes.Buffer
	if run(ctx, []string{"doctor", "--human"}, nil, &human) != 0 || !strings.Contains(human.String(), "checks") {
		t.Fatal("human rendering lost doctor result")
	}
	if err := os.WriteFile(".bge-seat", []byte(addr+"-other"), 0600); err != nil {
		t.Fatal(err)
	}
	if exit, _ := invoke(t, "doctor", ""); exit != 4 {
		t.Fatal("conflicting binding must fail closed")
	}
}

func TestLostWriteReply(t *testing.T) {
	t.Chdir(t.TempDir())
	ln, err := transport.Listen("")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	t.Setenv("BGE_ENDPOINT", ln.Addr().String())
	received := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			defer conn.Close()
			_, err = bufio.NewReader(conn).ReadBytes('\n')
		}
		received <- err
	}()
	exit, r := invoke(t, "undo -m m -s A --basis ctl.undo@2 --to 1 --command-id demo_revert_0001", "")
	if exit != 1 || r.Reject.Code != "OUTCOME_UNKNOWN" {
		t.Fatal("lost write reply must leave the outcome unknown")
	}
	if err := <-received; err != nil {
		t.Fatal(err)
	}
}
