package remote

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// Runner executes remote operations using the configured system ssh and git
// binaries. It never invokes a local shell.
type Runner struct {
	Config  Config
	RepoDir string
	Stdout  io.Writer
	Stderr  io.Writer
}

// New constructs a Runner using os.Stdout and os.Stderr when writers are nil.
func New(cfg Config, repoDir string, stdout, stderr io.Writer) *Runner {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	return &Runner{
		Config:  cfg,
		RepoDir: repoDir,
		Stdout:  stdout,
		Stderr:  stderr,
	}
}

func (r *Runner) out() io.Writer {
	if r.Stdout == nil {
		return os.Stdout
	}
	return r.Stdout
}

func (r *Runner) errOut() io.Writer {
	if r.Stderr == nil {
		return os.Stderr
	}
	return r.Stderr
}

// RunState describes the lifecycle state reported by Status.
type RunState string

const (
	StateStarting RunState = "starting"
	StateQueued   RunState = "queued"
	StateStale    RunState = "stale"
	StateRunning  RunState = "running"
	StateFinished RunState = "finished"
	StateDead     RunState = "dead"
	StateMissing  RunState = "missing"
)

// Status holds the parsed output of a remote `status <name>` call.
type Status struct {
	Name            string   `json:"name"`
	State           RunState `json:"state"`
	ExitCode        *int     `json:"exitCode,omitempty"`
	Position        int      `json:"position,omitempty"`
	HeartbeatAgeSec *int64   `json:"heartbeatAgeSec,omitempty"`
	Commit          string   `json:"commit,omitempty"`
	LogLines        int      `json:"logLines"`
	OutSize         string   `json:"outSize,omitempty"`
	Tail            []string `json:"tail,omitempty"`
	Raw             string   `json:"raw,omitempty"`
}

var (
	reStatusFinished = regexp.MustCompile(`^\[remote\]\s+finished,\s+exit\s+(-?\d+)\s*$`)
	reStatusRunning  = regexp.MustCompile(`^\[remote\]\s+running,\s+heartbeat\s+(-?\d+)\s*s\s+ago\s*$`)
	reStatusDead     = regexp.MustCompile(`^\[remote\]\s+dead without exit code\s*$`)
	reStatusMissing  = regexp.MustCompile(`^\[remote\]\s+no such run\s*$`)
	reStatusMeta     = regexp.MustCompile(`^commit\s+([^,]+),\s+log\s+(\d+)\s+lines,\s+out\s+(.+)\s*$`)
)

// ParseStatus parses the text emitted by `status <name>`.
func ParseStatus(name, output string) Status {
	if st, ok := parseQueueStatus(name, output); ok {
		return st
	}
	st := Status{Name: name, Raw: output, State: StateMissing}
	normalized := strings.ReplaceAll(output, "\r\n", "\n")
	lines := strings.Split(strings.TrimRight(normalized, "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return st
	}
	headerDone := false
	metaDone := false
	for _, line := range lines {
		if !headerDone {
			if line == "[remote] starting" {
				st.State = StateStarting
				headerDone = true
				continue
			}
			stale := strings.HasPrefix(line, "[remote] stale,")
			if stale {
				line = strings.Replace(line, "stale,", "running,", 1)
			}
			if m := reStatusFinished.FindStringSubmatch(line); m != nil {
				st.State = StateFinished
				if code, err := strconv.Atoi(m[1]); err == nil {
					st.ExitCode = &code
				}
				headerDone = true
				continue
			}
			if m := reStatusRunning.FindStringSubmatch(line); m != nil {
				st.State = StateRunning
				if stale {
					st.State = StateStale
				}
				if age, err := strconv.ParseInt(m[1], 10, 64); err == nil {
					st.HeartbeatAgeSec = &age
				}
				headerDone = true
				continue
			}
			if reStatusDead.MatchString(line) {
				st.State = StateDead
				headerDone = true
				continue
			}
			if reStatusMissing.MatchString(line) {
				st.State = StateMissing
				headerDone = true
				continue
			}
		}
		if headerDone && !metaDone {
			if m := reStatusMeta.FindStringSubmatch(line); m != nil {
				st.Commit = strings.TrimSpace(m[1])
				if n, err := strconv.Atoi(m[2]); err == nil {
					st.LogLines = n
				}
				st.OutSize = strings.TrimSpace(m[3])
				metaDone = true
				continue
			}
		}
		if headerDone && metaDone {
			st.Tail = append(st.Tail, line)
		}
	}
	return st
}

func (r *Runner) execCmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	if r.RepoDir != "" {
		cmd.Dir = r.RepoDir
	}
	// Only keep the system search path, user configuration, agent socket,
	// locale and temporary directories. Neither transport inherits overrides.
	cmd.Env = []string{"GIT_TERMINAL_PROMPT=0"}
	for _, k := range []string{"PATH", "HOME", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "SYSTEMROOT", "WINDIR", "TEMP", "TMP", "TMPDIR", "APPDATA", "LOCALAPPDATA", "PROGRAMDATA", "LANG", "LC_ALL", "SSH_AUTH_SOCK"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	// Use the same OpenSSH executable for Git and direct connections.
	if ssh, err := exec.LookPath(r.Config.sshBin()); err == nil {
		cmd.Env = append(cmd.Env, "GIT_SSH="+ssh, "GIT_SSH_VARIANT=ssh")
	}
	hideWindow(cmd)
	return cmd
}

func (r *Runner) sshArgs(remoteCmd string) []string {
	args := []string{"-o", "BatchMode=yes"}
	args = append(args, r.Config.SSHArgs...)
	args = append(args, "--", r.Config.Host, remoteCmd)
	return args
}

func exitCodeOf(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	return 1, err
}

func (r *Runner) runSSHScript(ctx context.Context, script string, stdout, stderr io.Writer) (int, error) {
	cmd := r.execCmd(ctx, r.Config.sshBin(), r.sshArgs("bash -s")...)
	cmd.Stdin = strings.NewReader(script)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return exitCodeOf(cmd.Run())
}

func (r *Runner) checkClean(ctx context.Context) error {
	cmd := r.execCmd(ctx, r.Config.gitBin(), "status", "--porcelain")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git status failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if strings.TrimSpace(stdout.String()) != "" {
		return errors.New("working tree is dirty; commit changes or run from a clean worktree")
	}
	return nil
}

func (r *Runner) transfer(ctx context.Context, commitRef string) (string, error) {
	if err := ValidateCommitArg(commitRef); err != nil {
		return "", err
	}
	if err := r.checkClean(ctx); err != nil {
		return "", err
	}
	revCmd := r.execCmd(ctx, r.Config.gitBin(), "rev-parse", "--verify", "--end-of-options", commitRef+"^{commit}")
	var revOut, revErr bytes.Buffer
	revCmd.Stdout = &revOut
	revCmd.Stderr = &revErr
	if err := revCmd.Run(); err != nil {
		msg := strings.TrimSpace(revErr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("unknown commit %q: %s", commitRef, msg)
	}
	sha := strings.TrimSpace(revOut.String())
	if err := ValidateFullSHA(sha); err != nil {
		return "", err
	}
	if r.Config.QueueCommand != "" {
		return sha, r.sendPack(ctx, sha)
	}

	refspec := sha + ":refs/gate/" + sha
	pushCmd := r.execCmd(ctx, r.Config.gitBin(), "push", "-q", "--", r.Config.GitRemote, refspec)
	var pushErr bytes.Buffer
	pushCmd.Stdout = io.Discard
	pushCmd.Stderr = &pushErr
	if err := pushCmd.Run(); err != nil {
		msg := strings.TrimSpace(pushErr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git push %s to %s failed: %s", sha[:12], r.Config.GitRemote, msg)
	}
	return sha, nil
}

// Shell executes a command on the remote host and streams stdout and stderr.
func (r *Runner) Shell(ctx context.Context, cmdArgs []string) (int, error) {
	if r.Config.QueueCommand != "" {
		if err := r.Config.Validate("sh"); err != nil {
			return 1, err
		}
		cmd, err := ComposeCommand(cmdArgs)
		if err != nil {
			return 1, err
		}
		return r.submit(ctx, "sh", "sh-"+rand.Text(), "", cmd)
	}
	script, err := BuildShellScript(r.Config, cmdArgs)
	if err != nil {
		return 1, err
	}
	return r.runSSHScript(ctx, script, r.out(), r.errOut())
}

// Gate verifies the local tree is clean, transfers commitRef, checks it out cleanly
// on the remote host, runs cmdArgs, streams output, and returns the remote exit code.
func (r *Runner) Gate(ctx context.Context, commitRef string, cmdArgs []string) (int, error) {
	return r.runCommit(ctx, "gate", "gate-"+rand.Text(), commitRef, cmdArgs)
}

// Start launches a detached run under runsRoot/<name>. It refuses dirty trees,
// unknown commits, and existing run names.
func (r *Runner) Start(ctx context.Context, name, commitRef string, cmdArgs []string) (int, error) {
	return r.runCommit(ctx, "start", name, commitRef, cmdArgs)
}

func (r *Runner) runCommit(ctx context.Context, mode, name, commitRef string, cmdArgs []string) (int, error) {
	if err := r.Config.Validate(mode); err != nil {
		return 1, err
	}
	if err := ValidateName(name); err != nil {
		return 1, err
	}
	cmd, err := ComposeCommand(cmdArgs)
	if err != nil {
		return 1, err
	}
	sha, err := r.transfer(ctx, commitRef)
	if err != nil {
		return 1, err
	}
	if r.Config.QueueCommand != "" {
		return r.submit(ctx, mode, name, sha, cmd)
	}
	var script string
	if mode == "gate" {
		script, err = BuildGateScript(r.Config, sha, cmdArgs)
	} else {
		script, err = BuildStartScript(r.Config, name, sha, cmdArgs)
	}
	if err != nil {
		return 1, err
	}
	return r.runSSHScript(ctx, script, r.out(), r.errOut())
}

// Status queries the remote run state, writing output to Stdout and returning
// the parsed Status alongside the remote exit code (4 when missing).
func (r *Runner) Status(ctx context.Context, name string) (Status, int, error) {
	if r.Config.QueueCommand != "" {
		return r.queueStatus(ctx, name, r.out())
	}
	script, err := BuildStatusScript(r.Config, name)
	if err != nil {
		return Status{}, 1, err
	}
	var buf bytes.Buffer
	mw := io.MultiWriter(r.out(), &buf)
	code, err := r.runSSHScript(ctx, script, mw, r.errOut())
	st := ParseStatus(name, buf.String())
	if code == 4 {
		st.State = StateMissing
	}
	return st, code, err
}

// Inputs collects files matching Config.InputPatterns (filtered by the built-in
// and configured deny lists) and streams them as a tar archive to inputsRoot.
func (r *Runner) Inputs(ctx context.Context) (int, error) {
	remoteCmd, err := BuildInputsCommand(r.Config)
	if err != nil {
		return 1, err
	}
	repoDir := r.RepoDir
	if repoDir == "" {
		repoDir, err = os.Getwd()
		if err != nil {
			return 1, err
		}
	}
	files, err := CollectInputs(repoDir, r.Config.InputPatterns, r.Config.DenyPatterns)
	if err != nil {
		return 1, err
	}
	if len(files) == 0 {
		fmt.Fprintln(r.out(), "[remote] synced 0 input files")
		return 0, nil
	}

	// Validate the entire snapshot before sending any of it.
	snapshot, err := os.CreateTemp("", "bge-inputs-*")
	if err != nil {
		return 1, err
	}
	defer os.Remove(snapshot.Name())
	defer snapshot.Close()
	if err := snapshotInputs(snapshot, repoDir, files, r.Config.DenyPatterns); err != nil {
		return 1, err
	}
	if _, err := snapshot.Seek(0, io.SeekStart); err != nil {
		return 1, err
	}
	cmd := r.execCmd(ctx, r.Config.sshBin(), r.sshArgs(remoteCmd)...)
	cmd.Stdin = snapshot
	cmd.Stdout = r.out()
	cmd.Stderr = r.errOut()
	code, waitErr := exitCodeOf(cmd.Run())
	if code == 0 && waitErr == nil {
		fmt.Fprintf(r.out(), "[remote] synced %d input files\n", len(files))
	}
	return code, waitErr
}

func writeInputsTar(dst io.Writer, repoDir string, files []string) error {
	return snapshotInputs(dst, repoDir, files, nil)
}

func snapshotInputs(dst io.Writer, repoDir string, files, deny []string) error {
	root, err := os.OpenRoot(repoDir)
	if err != nil {
		return err
	}
	defer root.Close()
	tw := tar.NewWriter(dst)
	for _, rel := range files {
		if blocked, _, err := IsDenied(rel, deny); err != nil || blocked {
			return errUnsafeInput
		}
		f, st, err := inputFile(root, rel)
		if err != nil {
			return err
		}
		err = tw.WriteHeader(&tar.Header{Name: rel, Mode: 0600, Size: st.Size()})
		if err == nil {
			_, err = io.Copy(tw, f)
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
		again, after, err := inputFile(root, rel)
		if err != nil {
			return err
		}
		if err := again.Close(); err != nil {
			return err
		}
		if !os.SameFile(st, after) || st.Size() != after.Size() || !st.ModTime().Equal(after.ModTime()) {
			return fmt.Errorf("input changed: %q", rel)
		}
	}
	return tw.Close()
}

type stringListFlag []string

func (f *stringListFlag) String() string { return strings.Join(*f, ",") }
func (f *stringListFlag) Set(v string) error {
	*f = append(*f, v)
	return nil
}

type envMapFlag map[string]string

func (f *envMapFlag) String() string { return "" }
func (f *envMapFlag) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok {
		return fmt.Errorf("env flag %q must be KEY=VALUE", v)
	}
	if *f == nil {
		*f = make(map[string]string)
	}
	(*f)[k] = val
	return nil
}

type optionalStringFlag struct {
	set bool
	val string
}

func (f *optionalStringFlag) String() string { return f.val }
func (f *optionalStringFlag) Set(v string) error {
	f.set = true
	f.val = v
	return nil
}
func (f *optionalStringFlag) ptr() *string {
	if !f.set {
		return nil
	}
	v := f.val
	return &v
}

type optionalIntFlag struct {
	set bool
	val int
}

func (f *optionalIntFlag) String() string { return strconv.Itoa(f.val) }
func (f *optionalIntFlag) Set(v string) error {
	n, err := strconv.Atoi(v)
	if err != nil {
		return err
	}
	f.set = true
	f.val = n
	return nil
}
func (f *optionalIntFlag) ptr() *int {
	if !f.set {
		return nil
	}
	v := f.val
	return &v
}

// SplitCommandArgs splits arguments on the first "--" separator.
func SplitCommandArgs(args []string) (pre, cmd []string, err error) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:], nil
		}
	}
	return nil, nil, errors.New("missing -- before remote command")
}

// RunCLI parses flags and executes a subcommand, returning the process exit code.
func RunCLI(args []string, stdout, stderr io.Writer) int {
	return RunCLIContext(context.Background(), args, stdout, stderr)
}

// RunCLIContext propagates caller cancellation through all child processes.
func RunCLIContext(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}

	fs := flag.NewFlagSet("remote", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		printUsage(fs.Output())
		fs.PrintDefaults()
	}

	var (
		configFile    string
		repoDir       string
		host          optionalStringFlag
		repoPath      optionalStringFlag
		workRoot      optionalStringFlag
		runsRoot      optionalStringFlag
		inputsRoot    optionalStringFlag
		gitRemote     optionalStringFlag
		queueCommand  optionalStringFlag
		timeout       optionalIntFlag
		sshBin        optionalStringFlag
		gitBin        optionalStringFlag
		width         optionalIntFlag
		pathPrefix    stringListFlag
		inputPatterns stringListFlag
		denyPatterns  stringListFlag
		cleanExclude  stringListFlag
		sshArgs       stringListFlag
		envVars       envMapFlag
	)

	fs.StringVar(&configFile, "config", "", "path to JSON config file")
	fs.StringVar(&repoDir, "repo-dir", "", "local repository directory (defaults to current working directory)")
	fs.Var(&host, "host", "remote ssh host or alias")
	fs.Var(&repoPath, "repo-path", "remote bare git repository path")
	fs.Var(&workRoot, "work-root", "remote root for gate checkouts")
	fs.Var(&runsRoot, "runs-root", "remote root for detached runs")
	fs.Var(&inputsRoot, "inputs-root", "remote root for synced inputs")
	fs.Var(&gitRemote, "git-remote", "local git remote name pointing at the remote bare repo")
	fs.Var(&sshBin, "ssh", "path to ssh binary")
	fs.Var(&gitBin, "git", "path to git binary")
	fs.Var(&queueCommand, "queue-command", "absolute remote executable reading one JSON request on stdin")
	fs.Var(&width, "width", "queue cores (1..48) or direct GOMAXPROCS")
	fs.Var(&timeout, "timeout", "queue seconds including wait (1..604800, default 86400)")
	fs.Var(&pathPrefix, "path-prefix", "remote PATH prefix directory (repeatable)")
	fs.Var(&inputPatterns, "input", "relative input glob pattern for inputs command (repeatable)")
	fs.Var(&denyPatterns, "deny", "additional deny pattern for inputs command (repeatable)")
	fs.Var(&cleanExclude, "clean-exclude", "pattern excluded from remote git clean (repeatable)")
	fs.Var(&sshArgs, "ssh-arg", "extra ssh argument (repeatable)")
	fs.Var(&envVars, "env", "remote environment variable KEY=VALUE (repeatable)")

	if len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		fs.SetOutput(stdout)
		fs.Usage()
		return 0
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 {
		printUsage(stderr)
		return 2
	}
	sub := rest[0]
	subArgs := rest[1:]

	cfg, err := LoadConfig(Overrides{
		ConfigFile:    configFile,
		Host:          host.ptr(),
		RepoPath:      repoPath.ptr(),
		WorkRoot:      workRoot.ptr(),
		RunsRoot:      runsRoot.ptr(),
		InputsRoot:    inputsRoot.ptr(),
		GitRemote:     gitRemote.ptr(),
		QueueCommand:  queueCommand.ptr(),
		Timeout:       timeout.ptr(),
		Env:           envVars,
		PathPrefix:    pathPrefix,
		InputPatterns: inputPatterns,
		DenyPatterns:  denyPatterns,
		CleanExclude:  cleanExclude,
		Width:         width.ptr(),
		SSHBinary:     sshBin.ptr(),
		GitBinary:     gitBin.ptr(),
		SSHArgs:       sshArgs,
	}, os.LookupEnv)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}

	runner := New(cfg, repoDir, stdout, stderr)

	var code int
	switch sub {
	case "gate":
		pre, cmd, err := SplitCommandArgs(subArgs)
		if err != nil || len(pre) != 1 || len(cmd) == 0 {
			fmt.Fprintln(stderr, "usage: gate <commit> -- <command...>")
			return 2
		}
		code, err = runner.Gate(ctx, pre[0], cmd)
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
		}
	case "start":
		pre, cmd, err := SplitCommandArgs(subArgs)
		if err != nil || len(pre) != 2 || len(cmd) == 0 {
			fmt.Fprintln(stderr, "usage: start <name> <commit> -- <command...>")
			return 2
		}
		code, err = runner.Start(ctx, pre[0], pre[1], cmd)
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
		}
	case "status":
		if len(subArgs) != 1 {
			fmt.Fprintln(stderr, "usage: status <name>")
			return 2
		}
		_, code, err = runner.Status(ctx, subArgs[0])
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
		}
	case "pulse":
		stop := ""
		if len(subArgs) == 4 && subArgs[2] == "--stop" && subArgs[3] != "" {
			stop = subArgs[3]
		} else if len(subArgs) != 2 {
			fmt.Fprintln(stderr, "usage: pulse <name> <commit> [--stop <digest>]")
			return 2
		}
		code, err = runner.pulse(ctx, subArgs[0], subArgs[1], stop)
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
		}
	case "fetch":
		file := ""
		if len(subArgs) == 4 && subArgs[2] == "--file" && subArgs[3] != "" {
			file = subArgs[3]
		} else if len(subArgs) != 2 {
			fmt.Fprintln(stderr, "usage: fetch <name> <local-dir> [--file <artifact-name>]")
			return 2
		}
		code, err = runner.fetch(ctx, subArgs[0], subArgs[1], file)
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
		}
	case "sh":
		pre, cmd, err := SplitCommandArgs(subArgs)
		if err != nil || len(pre) != 0 || len(cmd) == 0 {
			fmt.Fprintln(stderr, "usage: sh -- <command...>")
			return 2
		}
		code, err = runner.Shell(ctx, cmd)
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
		}
	case "inputs":
		if len(subArgs) != 0 {
			fmt.Fprintln(stderr, "usage: inputs")
			return 2
		}
		code, err = runner.Inputs(ctx)
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
		}
	default:
		fmt.Fprintf(stderr, "unknown subcommand %q\n", sub)
		printUsage(stderr)
		return 2
	}
	return code
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: bge remote [flags] <subcommand> ... (or bgeremote)")
	fmt.Fprintln(w, "  gate   <commit> -- <command...>")
	fmt.Fprintln(w, "  start  <name> <commit> -- <command...>")
	fmt.Fprintln(w, "  status <name>")
	fmt.Fprintln(w, "  pulse  <name> <commit> [--stop <digest>] (private paired controller)")
	fmt.Fprintln(w, "  fetch  <name> <local-dir> [--file <artifact-name>]")
	fmt.Fprintln(w, "  sh     -- <command...>")
	fmt.Fprintln(w, "  inputs")
	fmt.Fprintln(w, `
Set BGE_REMOTE_CONFIG to a JSON file. Flags override BGE_REMOTE_* and file settings.
For shared hosts set host, queueCommand, width, repoPath and runsRoot.
The queue owns checkout, scratch and CPU assignment. Omit queueCommand for direct SSH.
Example: bge remote --width 4 --timeout 600 gate HEAD -- go version
Use bge gate NAME --game ID --remote --out NEW_DIR for the current checkout's evidence.
After a lost connection use status NAME before retrying. Fetch needs a new directory.`)
}
