package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The adapter reads exactly one JSON object through EOF. Keep the job command
// off the ssh command line. Only pack upload and artifact transfer use separate
// binary streams.
func (r *Runner) queue(ctx context.Context, spec any, out io.Writer) (int, error) {
	exe, err := Quote(r.Config.QueueCommand)
	if err != nil {
		return 1, err
	}
	data, err := json.Marshal(spec)
	if err != nil {
		return 1, err
	}
	cmd := r.execCmd(ctx, r.Config.sshBin(), r.sshArgs("umask 077 && exec "+exe)...)
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout = out
	cmd.Stderr = r.errOut()
	return exitCodeOf(cmd.Run())
}

func (r *Runner) submit(ctx context.Context, mode, name, sha, command string) (int, error) {
	env, err := environment(r.Config)
	if err != nil {
		return 1, err
	}
	// The scheduler owns the checkout. Refuse a wrong revision or tracked
	// changes before executing any part of the requested command.
	check := ""
	if sha != "" {
		check = `test "$(git rev-parse --verify HEAD)" = ` + sha + "\ngit diff-index --quiet HEAD --\n"
	}
	command = "set -e\numask 077\n" + check + env + command
	if !utf8.ValidString(command) {
		return 1, errors.New("queue command must be valid UTF-8")
	}
	timeout := r.Config.Timeout
	if timeout == 0 {
		timeout = 86400
	}
	code, err := r.queue(ctx, map[string]any{
		"mode": mode, "name": name, "sha": sha, "command": command,
		"cores": r.Config.Width, "timeout": timeout,
	}, r.out())
	if err != nil || code == 255 || code < 0 {
		fmt.Fprintf(r.errOut(), "check remote status %s before retrying\n", name)
	}
	return code, err
}

// sendPack transfers only missing history. Neither end creates or moves refs.
func (r *Runner) sendPack(ctx context.Context, sha string) error {
	list := r.execCmd(ctx, r.Config.gitBin(), "rev-list", "--max-count=512", sha)
	list.Stderr = r.errOut()
	raw, err := list.Output()
	if err != nil {
		return fmt.Errorf("git rev-list: %w", err)
	}
	history := strings.Fields(string(raw))
	if len(history) == 0 || history[0] != sha || len(history) > 512 {
		return errors.New("invalid git history")
	}
	for _, h := range history {
		if err := ValidateFullSHA(h); err != nil {
			return err
		}
	}
	var reply bytes.Buffer
	code, err := r.queue(ctx, map[string]any{"mode": "probe", "history": history}, &reply)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("queue probe exited %d", code)
	}
	base := strings.TrimSpace(reply.String())
	if base == sha {
		return nil
	}
	revs := sha + "\n"
	if base != "" {
		if !slices.Contains(history, base) {
			return errors.New("queue probe returned an unknown revision")
		}
		revs += "^" + base + "\n"
	}
	// Finish packing locally before opening a connection to index-pack.
	file, err := os.CreateTemp("", "bge-pack-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	pack := r.execCmd(ctx, r.Config.gitBin(), "pack-objects", "--threads=2", "--stdout", "--revs")
	pack.Stdin = strings.NewReader(revs)
	pack.Stdout = file
	pack.Stderr = r.errOut()
	if err := pack.Run(); err != nil {
		return fmt.Errorf("git pack-objects: %w", err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	repo, err := Quote(r.Config.RepoPath)
	if err != nil {
		return err
	}
	upload := r.execCmd(ctx, r.Config.sshBin(), r.sshArgs(prelude+"physical "+repo+"\ngit --git-dir="+repo+" index-pack --stdin")...)
	upload.Stdin = file
	upload.Stderr = r.errOut()
	if err := upload.Run(); err != nil {
		return fmt.Errorf("git index-pack: %w", err)
	}
	return nil
}

var queueMetrics = regexp.MustCompile(`^(?:unknown|(?:[0-9]{1,2}\.[0-9]{2}|100\.00)%), running=[0-9]+, lanes=[1-9][0-9]*, cpu_limit=[1-9][0-9]*$`)

// QueueControlLine removes only the scheduler's optional I/O report from
// one control line. Never strip anything from a command payload or log.
func QueueControlLine(line string) string {
	head, metrics, ok := strings.Cut(line, ", io some avg10=")
	if ok && !queueMetrics.MatchString(metrics) {
		return ""
	}
	return head
}

var queueHeader = regexp.MustCompile(`^\[[^\]]+\] (\S+) (queued position ([1-9]\d*)(?: last hold .*?)?|running|finished, exit (\d+)|dead without exit code)(?: CPUs [0-9,]+)?(?:, heartbeat (-?\d+) s ago)?$`)

// Only the first two lines are control data. A log can contain arbitrary
// strings, including successful status reports from nested jobs.
func parseQueueStatus(name, output string) (Status, bool) {
	st := Status{Name: name, Raw: output}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(output, "\r\n", "\n"), "\n"), "\n")
	m := queueHeader.FindStringSubmatch(QueueControlLine(lines[0]))
	if m == nil || m[1] != name {
		return st, false
	}
	if m[5] != "" {
		age, err := strconv.ParseInt(m[5], 10, 64)
		if err != nil {
			return st, false
		}
		st.HeartbeatAgeSec = &age
	}
	switch {
	case m[3] != "":
		st.State = StateQueued
		n, err := strconv.Atoi(m[3])
		if err != nil {
			return st, false
		}
		st.Position = n
	case m[4] != "":
		st.State = StateFinished
		n, err := strconv.ParseUint(m[4], 10, 8)
		if err != nil {
			return st, false
		}
		rc := int(n)
		st.ExitCode = &rc
	case m[2] == "running":
		st.State = StateRunning
		if st.HeartbeatAgeSec != nil && *st.HeartbeatAgeSec > 60 {
			st.State = StateStale
		}
	default:
		st.State = StateDead
	}
	if len(lines) > 1 {
		commit, ok := strings.CutPrefix(lines[1], "commit ")
		if !ok || commit != "shell" && ValidateFullSHA(commit) != nil {
			return st, false
		}
		st.Commit = commit
		st.Tail = lines[2:]
	}
	return st, true
}

func (r *Runner) queueStatus(ctx context.Context, name string, out io.Writer) (Status, int, error) {
	if err := r.Config.Validate("status"); err != nil {
		return Status{}, 1, err
	}
	if err := ValidateName(name); err != nil {
		return Status{}, 1, err
	}
	var buf bytes.Buffer
	code, err := r.queue(ctx, map[string]string{"mode": "status", "name": name}, io.MultiWriter(out, &buf))
	if code == 4 {
		return Status{Name: name, State: StateMissing, Raw: buf.String()}, code, err
	}
	if code != 0 || err != nil {
		return Status{Name: name, Raw: buf.String()}, code, err
	}
	st, ok := parseQueueStatus(name, buf.String())
	if !ok {
		return Status{}, 1, errors.New("invalid queue status response")
	}
	return st, 0, nil
}
