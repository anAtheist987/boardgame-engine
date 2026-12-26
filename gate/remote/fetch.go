package remote

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxArchive = 1 << 30
	maxEntries = 10000
	maxLeaf    = 64 << 20
)

// Fetch publishes a complete run at a new destination only after ssh exits cleanly.
func (r *Runner) Fetch(ctx context.Context, name, destDir string) (int, error) {
	return r.fetch(ctx, name, destDir, "")
}

func (r *Runner) fetch(ctx context.Context, name, destDir, file string) (int, error) {
	command, err := fetchCommand(r.Config, name, file)
	if err != nil {
		return 1, err
	}
	var want Status
	if r.Config.QueueCommand != "" {
		if _, err := newDestination(destDir); err != nil {
			return 1, err
		}
		var code int
		want, code, err = r.queueStatus(ctx, name, io.Discard)
		if code != 0 || err != nil {
			return code, err
		}
		if want.State != StateFinished {
			return 5, errors.New("run not finished")
		}
		if want.Commit == "" {
			return 1, errors.New("missing commit in queue status")
		}
	}
	return r.receiveFile(ctx, command, destDir, ".", want, file)
}

func newDestination(dest string) (string, error) {
	if strings.TrimSpace(dest) == "" {
		return "", errors.New("empty destination")
	}
	dest, err := filepath.Abs(dest)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		return "", fmt.Errorf("destination must be new: %s", dest)
	}
	return dest, nil
}

func (r *Runner) receive(ctx context.Context, command, dest, subdir string, want Status) (int, error) {
	return r.receiveFile(ctx, command, dest, subdir, want, "")
}

func (r *Runner) receiveFile(ctx context.Context, command, dest, subdir string, want Status, file string) (int, error) {
	dest, err := newDestination(dest)
	if err != nil {
		return 1, err
	}
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return 1, err
	}
	stage, err := os.MkdirTemp(parent, ".fetch-*")
	if err != nil {
		return 1, err
	}
	defer os.RemoveAll(stage)
	cmd := r.execCmd(ctx, r.Config.sshBin(), r.sshArgs(command)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 1, err
	}
	cmd.Stderr = r.errOut()
	if err := cmd.Start(); err != nil {
		return 1, err
	}
	var extractErr error
	if file == "" {
		extractErr = extractFetchTar(stdout, stage)
	} else {
		// Reserve space for metadata and tar padding. Reject oversized
		// parts at the header, before materializing them on disk.
		extractErr = extractSelected(stdout, stage, maxLeaf+(1<<20), 5, file)
	}
	// Close the pipe on rejection. The sender sees a broken pipe and we
	// reap our own transport without signaling a possibly exited process.
	if extractErr != nil && !errors.Is(extractErr, io.ErrUnexpectedEOF) {
		stdout.Close()
	}
	code, waitErr := exitCodeOf(cmd.Wait())
	if code > 0 {
		return code, waitErr
	}
	if extractErr != nil {
		return 1, extractErr
	}
	if code != 0 {
		return 1, waitErr
	}
	if err := validateRun(stage, subdir, want); err != nil {
		return 1, err
	}
	if file != "" {
		items, err := os.ReadDir(filepath.Join(stage, "out"))
		if err != nil || len(items) != 1 || items[0].Name() != file || !items[0].Type().IsRegular() {
			return 1, errors.New("fetched output differs from requested file")
		}
	}
	if _, err := newDestination(dest); err != nil {
		return 1, err
	}
	if err := os.Rename(filepath.Join(stage, subdir), dest); err != nil {
		return 1, err
	}
	return 0, nil
}

// SSH success and a complete tar trailer do not guarantee all artifacts arrived.
func validateRun(dir, subdir string, want Status) error {
	for _, name := range []string{"out", subdir} {
		if st, err := os.Stat(filepath.Join(dir, name)); err != nil || !st.IsDir() {
			return fmt.Errorf("missing evidence directory %s", name)
		}
	}
	for _, name := range []string{"log", "exit", "commit"} {
		file := filepath.Join(dir, name)
		st, err := os.Stat(file)
		if err != nil || !st.Mode().IsRegular() {
			return fmt.Errorf("missing run file %s", name)
		}
		if name == "log" {
			continue
		}
		if st.Size() > 66 {
			return fmt.Errorf("oversized %s", name)
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		value := strings.TrimSpace(string(b))
		if name == "commit" {
			if want.Commit != "" && want.Commit != value {
				return errors.New("fetched commit differs from requested run")
			}
			if want.Commit == "shell" && subdir == "." {
				continue
			}
			if err := ValidateFullSHA(value); err != nil {
				return err
			}
		} else if n, err := strconv.ParseUint(value, 10, 8); err != nil {
			return fmt.Errorf("invalid exit status: %w", err)
		} else if want.ExitCode != nil && int(n) != *want.ExitCode {
			return errors.New("fetched exit differs from remote status")
		}
	}
	return nil
}

func extractFetchTar(src io.Reader, dest string) error {
	return extractLimited(src, dest, maxArchive, maxEntries)
}

func extractLimited(src io.Reader, dest string, limit int64, entries int) error {
	return extractSelected(src, dest, limit, entries, "")
}

func extractSelected(src io.Reader, dest string, limit int64, entries int, file string) error {
	lr := &io.LimitedReader{R: src, N: limit + 1}
	tr := tar.NewReader(lr)
	names := make(map[string]string)
	seen := make(map[string]bool)
	remaining := limit // Account for expanded sparse data separately from wire bytes.
	var padding int64
	for {
		before := lr.N
		h, err := tr.Next()
		if lr.N <= 0 {
			return errors.New("archive exceeds wire limit")
		}
		if err == io.EOF {
			// archive/tar also accepts EOF on a block boundary. Require both
			// trailer blocks, with at most a GNU tar record of zero padding.
			if len(seen) == 0 && before != lr.N {
				return errors.New("empty tar archive")
			}
			if before-lr.N != padding+1024 {
				return io.ErrUnexpectedEOF
			}
			tail, err := io.ReadAll(io.LimitReader(lr, 10241))
			if err != nil {
				return err
			}
			if lr.N <= 0 || len(tail) > 10240 || len(tail)%512 != 0 || len(bytes.Trim(tail, "\x00")) != 0 {
				return errors.New("invalid archive tail or size")
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}
		if h.Size < 0 || h.Size >= lr.N || h.Size > remaining || len(seen) >= entries {
			return errors.New("archive exceeds limit")
		}
		remaining -= h.Size
		padding = (-h.Size) & 511
		rel, err := validateFetchEntry(h.Name)
		if err != nil {
			return err
		}
		dir := h.Typeflag == tar.TypeDir
		if file != "" && (h.Size > maxLeaf || strings.HasPrefix(rel, "out/") && (rel != "out/"+file || dir) ||
			rel != "out/"+file && h.Size > 64<<10) {
			return errors.New("unexpected artifact or size")
		}
		if seen[rel] || (!dir && h.Typeflag != tar.TypeReg) || (dir && h.Size != 0) ||
			(rel == "out" && !dir) || (dir && rel != "out" && !strings.HasPrefix(rel, "out/")) {
			return fmt.Errorf("duplicate or invalid archive entry %q", rel)
		}
		seen[rel] = true
		parts := strings.Split(rel, "/")
		for i := range parts {
			p := strings.Join(parts[:i+1], "/")
			key := strings.ToUpper(p)
			if prior, ok := names[key]; ok {
				if prior != p {
					return fmt.Errorf("case collision %q", rel)
				}
			} else {
				if len(names) >= entries {
					return errors.New("too many archive paths")
				}
				names[key] = p
			}
			target := filepath.Join(dest, filepath.FromSlash(p))
			if dir || i < len(parts)-1 {
				if err := os.Mkdir(target, 0700); err != nil {
					st, e := os.Lstat(target)
					if !os.IsExist(err) || e != nil || !st.IsDir() {
						return err
					}
				}
				continue
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			_, copyErr := io.CopyN(f, tr, h.Size)
			if err := errors.Join(copyErr, f.Close()); err != nil {
				return err
			}
		}
	}
}

func validateFetchEntry(name string) (string, error) {
	rel := strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/")
	if !fs.ValidPath(rel) || len(rel) > 4095 || strings.Count(rel, "/") > 128 ||
		!(rel == "log" || rel == "commit" || rel == "exit" || rel == "out" || strings.HasPrefix(rel, "out/")) {
		return "", fmt.Errorf("invalid artifact path %q", name)
	}
	for _, p := range strings.Split(rel, "/") {
		if !portableName(p) {
			return "", fmt.Errorf("nonportable path component %q", p)
		}
	}
	return rel, nil
}

func portableName(p string) bool {
	if len(p) > 255 || !utf8.ValidString(p) || strings.TrimRight(p, " .") != p || strings.ContainsAny(p, "<>:\"\\|?*") {
		return false
	}
	for _, r := range p {
		if r < 32 {
			return false
		}
	}
	base, _, _ := strings.Cut(strings.ToUpper(p), ".")
	base = strings.TrimRight(base, " ")
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
		n, size := utf8.DecodeRuneInString(base[3:])
		if size == len(base)-3 && strings.ContainsRune("0123456789¹²³", n) {
			return false
		}
	}
	return true
}
