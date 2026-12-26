package launcher

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/kernel/wire"
)

func binary(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// Only copies of this test executable with this exact name enter child mode.
// The launcher has no test flags, arbitrary arguments or environment overrides.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == binary("fake-harness") {
		os.Exit(fakeChild())
	}
	os.Exit(m.Run())
}

func fakeChild() int {
	dir, err := os.Getwd()
	if err != nil || len(os.Args) != 1 || os.Getenv("HOME") != dir || os.TempDir() != dir {
		return 1
	}
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		switch strings.ToUpper(key) {
		case "PATH", "BGE_ENDPOINT", "BGE_MATCH", "BGE_SEAT", "HOME", "TMPDIR":
		case "SYSTEMROOT", "USERPROFILE", "TEMP", "TMP", "APPDATA", "LOCALAPPDATA":
			if runtime.GOOS != "windows" {
				return 2
			}
		default:
			return 3
		}
	}
	if file, err := exec.LookPath("bge"); err != nil || file != filepath.Join(os.Getenv("PATH"), binary("bge")) {
		return 4
	}
	entries, err := os.ReadDir(".")
	_, env := os.LookupEnv("BGE_ENDPOINT")
	if err != nil || (env && len(entries) != 0) || (!env && (len(entries) != 1 || entries[0].Name() != ".bge-seat")) {
		return 5
	}
	if err := os.WriteFile("scratch", []byte("discard"), 0600); err != nil {
		return 6
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req := wire.Request{V: 1, Cmd: "view", Match: os.Getenv("BGE_MATCH"), Seat: os.Getenv("BGE_SEAT")}
	reply := transport.RoundTrip(ctx, req)
	if !reply.OK || reply.Rev != 42 {
		return 7
	}
	switch req.Seat {
	case "exit":
		return 0
	case "fail":
		return 8
	}
	// Only the launcher should terminate this child. Bound orphan lifetime
	// if the test parent itself is killed.
	<-ctx.Done()
	return 9
}

func fixture(t *testing.T) (Harness, string) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "test bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Harness{Executable: filepath.Join(bin, binary("fake-harness")), BGE: filepath.Join(bin, binary("bge"))}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(cfg.Executable, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(dst, src)
	if closeErr := dst.Close(); err != nil || closeErr != nil {
		t.Fatal("copy test child")
	}
	if err := os.WriteFile(cfg.BGE, []byte("path lookup only"), 0700); err != nil {
		t.Fatal(err)
	}
	// Keep the test's Unix socket name below platform limits.
	root, err := os.MkdirTemp("", "lh-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if os.RemoveAll(root) != nil {
			t.Error("fixture cleanup")
		}
	})
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(k, root)
	}
	t.Setenv("BGE_ENDPOINT", "invalid-parent-endpoint")
	t.Setenv("BGE_SEAT", "wrong")
	t.Setenv("LAUNCHER_TEST_CANARY", "parent-only")
	if err := os.WriteFile(filepath.Join(root, ".bge-seat"), []byte("invalid-parent-binding"), 0600); err != nil {
		t.Fatal(err)
	}
	return cfg, root
}

func TestFreshHarness(t *testing.T) {
	cfg, root := fixture(t)
	seen := map[string]bool{}
	for _, seat := range []string{"A", "B", "exit", "fail"} {
		t.Run(seat, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			b := binding(Delegate)
			b.Seat = seat
			revoke := make(chan struct{})
			b.Revoked = revoke
			cfg.WorkdirOnly = seat == "B" || seat == "exit"
			called := make(chan wire.Request, 1)
			s, err := Launch(ctx, b, func(ctx context.Context, r wire.Request) wire.Response {
				called <- r
				return projected(42)
			}, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if seen[s.Endpoint()] {
				t.Fatal("reused endpoint")
			}
			seen[s.Endpoint()] = true
			select {
			case req := <-called:
				if req.Match != b.Match || req.Seat != b.Seat || req.Cmd != "view" {
					t.Fatal("wrong binding")
				}
			case <-s.Done():
				select {
				case <-called:
				default:
					t.Fatal("child exited before calling the mock")
				}
			case <-ctx.Done():
				t.Fatal("child timed out")
			}
			var want error
			if seat == "fail" {
				want = ErrHarness
			}
			if seat == "A" || seat == "B" {
				dirs, err := filepath.Glob(filepath.Join(root, "bge-harness-*"))
				if err != nil || len(dirs) != 1 || seen[dirs[0]] {
					t.Fatal("expected one fresh directory")
				}
				dir := dirs[0]
				seen[dir] = true
				if _, err := os.Stat(filepath.Join(dir, "scratch")); err != nil {
					t.Fatal("child scratch missing")
				}
				info, err := os.Stat(dir)
				if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0700 {
					t.Fatal("directory permissions")
				}
				data, err := os.ReadFile(filepath.Join(dir, ".bge-seat"))
				if cfg.WorkdirOnly {
					if err != nil || string(data) != s.Endpoint()+"\n" {
						t.Fatal("workdir binding")
					}
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Fatal("redundant binding")
				}
				if seat == "A" {
					close(revoke)
				} else {
					cancel()
				}
			}
			retired(t, s, want)
			files, err := os.ReadDir(root)
			if err != nil || len(files) != 1 || files[0].Name() != ".bge-seat" {
				t.Fatalf("incomplete cleanup: %v (ReadDir error: %v)", files, err)
			}
		})
	}
}

func TestLaunchFailsClosed(t *testing.T) {
	cfg, root := fixture(t)
	h := func(context.Context, wire.Request) wire.Response { return projected(42) }
	for _, role := range []Role{Principal, Referee, Observer} {
		if _, err := Launch(context.Background(), binding(role), h, cfg); err != ErrBinding {
			t.Fatal("non-delegate launch")
		}
	}
	for _, bad := range []Harness{
		{Executable: "fake-harness", BGE: cfg.BGE},
		{Executable: cfg.Executable, BGE: "bge"},
		{Executable: cfg.Executable, BGE: cfg.Executable},
		{Executable: cfg.BGE, BGE: cfg.BGE}, // regular file, invalid executable format
	} {
		if _, err := Launch(context.Background(), binding(Delegate), h, bad); err != ErrHarness {
			t.Fatal("unexpected launch result")
		}
		files, err := os.ReadDir(root)
		if err != nil || len(files) != 1 || files[0].Name() != ".bge-seat" {
			t.Fatal("failed launch left artifacts")
		}
	}
}
