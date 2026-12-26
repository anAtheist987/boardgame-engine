package remote

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// BGE_TEST_QUEUE_FIXTURE names a disposable local queue executable alongside
// its repo.git and runs directory. Only SSH is replaced. The scheduler,
// git pack transfer, checkout, job, status and tar extraction all run on Linux.
func TestLinuxQueue(t *testing.T) {
	exe := os.Getenv("BGE_TEST_QUEUE_FIXTURE")
	if exe == "" {
		t.Skip("provide an isolated local queue with BGE_TEST_QUEUE_FIXTURE")
	}
	dir := filepath.Dir(exe)
	ssh := filepath.Join(t.TempDir(), "ssh")
	put(t, ssh, "#!/bin/bash\nexec bash -c \"${!#}\"\n")
	if err := os.Chmod(ssh, 0700); err != nil {
		t.Fatal(err)
	}
	src, sha := fixture(t)
	cfg := Config{Host: "local.invalid", QueueCommand: exe, RepoPath: dir + "/repo.git", RunsRoot: dir + "/runs", SSHBinary: ssh, Width: 2, Timeout: 90, Env: map[string]string{"LITERAL": "don't expand $here"}}
	var out, errs bytes.Buffer
	r := New(cfg, src.RepoPath, &out, &errs)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	require := func(want int) func(int, error) {
		return func(rc int, err error) {
			t.Helper()
			if err != nil || rc != want {
				t.Fatalf("exit %d, want %d: %v\n%s\n%s", rc, want, err, &out, &errs)
			}
		}
	}
	require(17)(r.Shell(ctx, []string{`test "$(nproc)" = 2 && test "$GOMAXPROCS" = 2 && test -d "$TMPDIR" && exit 17`}))
	require(0)(r.Gate(ctx, "HEAD", []string{`test "$(git rev-parse HEAD)" = ` + sha + ` && test "$(cat tracked)" = original && test "$TMPDIR" = "$GOTMPDIR" && test -z "$(git status --porcelain)"`}))
	// Advance the local fixture, so the next probe finds only the parent.
	put(t, filepath.Join(src.RepoPath, "tracked"), "second")
	if rc, err := r.Gate(ctx, "HEAD", []string{"true"}); rc == 0 || err == nil {
		t.Fatal("accepted dirty source")
	}
	commit := r.execCmd(ctx, "git", "-c", "user.name=fixture", "-c", "user.email=test@example.invalid", "commit", "-qm", "second", "--", "tracked")
	if b, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("commit fixture: %s %v", b, err)
	}
	require(0)(r.Gate(ctx, "HEAD", []string{`test "$(git rev-parse HEAD^)" = ` + sha + ` && test "$(cat tracked)" = second`}))
	// A named job can still request the original revision.
	require(0)(r.Start(ctx, "sample", sha, []string{`printf %s "$LITERAL" > "$BGE_OUT/value"; echo captured; exit 23`}))
	for {
		st, rc, err := r.Status(ctx, "sample")
		require(0)(rc, err)
		if st.State == StateFinished {
			if st.ExitCode == nil || *st.ExitCode != 23 || st.Commit != sha || len(st.Tail) == 0 || st.Tail[len(st.Tail)-1] != "captured" {
				t.Fatalf("%+v", st)
			}
			break
		}
		if st.State != StateRunning && st.State != StateQueued {
			t.Fatalf("%+v", st)
		}
		time.Sleep(100 * time.Millisecond)
	}
	dest := filepath.Join(t.TempDir(), "job")
	require(0)(r.Fetch(ctx, "sample", dest))
	for p, want := range map[string]string{"commit": sha + "\n", "exit": "23\n", "out/value": cfg.Env["LITERAL"]} {
		got, err := os.ReadFile(filepath.Join(dest, p))
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q %v", p, got, err)
		}
	}
	// An empty bare repository can add a clone warning ahead of the command.
	if log, err := os.ReadFile(filepath.Join(dest, "log")); err != nil || !strings.HasSuffix(string(log), "captured\n") {
		t.Fatalf("log: %q %v", log, err)
	}
	if rc, _ := r.Fetch(ctx, "sample", dest); rc == 0 {
		t.Fatal("reused destination")
	}
	if rc, _ := r.Start(ctx, "sample", sha, []string{"true"}); rc == 0 {
		t.Fatal("reused run name")
	}
	if _, rc, _ := r.Status(ctx, "missing"); rc != 4 {
		t.Fatal("missing status", rc)
	}
	r.Config.Timeout = 1
	require(124)(r.Shell(ctx, []string{"sleep 10"}))
	t.Log(out.String())
}
