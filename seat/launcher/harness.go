package launcher

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"bge.invalid/engine/unstable/transport"
)

// Harness selects trusted, absolute executable paths. WorkdirOnly selects
// .bge-seat instead of BGE_ENDPOINT. No parent arguments or environment overlay.
type Harness struct {
	Executable  string
	BGE         string
	WorkdirOnly bool
}

// StagingDir reserves a private local directory for a trusted supervisor.
// The caller owns cleanup after all workers have stopped.
func StagingDir() (string, error) {
	root := os.TempDir()
	if !filepath.IsAbs(root) || strings.ContainsAny(root, "\r\n") {
		return "", ErrHarness
	}
	return privateDir(root)
}

// Launch starts a delegate relay and a fresh foreground process together.
// Child exit retires the relay. Relay loss or cancellation stops the child.
func Launch(ctx context.Context, b Binding, upstream transport.Handler, cfg Harness) (*Session, error) {
	if b.Role != Delegate {
		return nil, ErrBinding
	}
	return start(ctx, b, upstream, &cfg)
}

func executable(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\x00\r\n") {
		return false
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Ext(path), ".exe")
	}
	return fi.Mode().Perm()&0111 != 0
}

func (cfg Harness) launch(ctx context.Context, b Binding, endpoint string) (*exec.Cmd, error) {
	bin := filepath.Dir(cfg.BGE)
	name := "bge"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if filepath.Base(cfg.BGE) != name || strings.ContainsRune(bin, os.PathListSeparator) ||
		!executable(cfg.BGE) || !executable(cfg.Executable) || strings.ContainsAny(endpoint, "\r\n") {
		return nil, ErrHarness
	}
	dir, err := StagingDir()
	if err != nil {
		return nil, ErrHarness
	}
	cmd := exec.CommandContext(ctx, cfg.Executable)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + bin, "BGE_MATCH=" + b.Match, "BGE_SEAT=" + b.Seat,
		"HOME=" + dir, "TMPDIR=" + dir,
	}
	platformSetup(cmd)
	if cfg.WorkdirOnly {
		err = os.WriteFile(filepath.Join(dir, ".bge-seat"), []byte(endpoint+"\n"), 0600)
	} else {
		cmd.Env = append(cmd.Env, "BGE_ENDPOINT="+endpoint)
	}
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		if os.RemoveAll(dir) != nil {
			return nil, ErrCleanup
		}
		return nil, ErrHarness
	}
	return cmd, nil
}
