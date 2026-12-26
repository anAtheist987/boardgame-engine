package remote

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func buildFakeBinary(t *testing.T, name, src string) string {
	t.Helper()
	dir := t.TempDir()
	goFile := filepath.Join(dir, name+".go")
	if err := os.WriteFile(goFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, name)
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, goFile)
	hideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", name, err, out)
	}
	return bin
}

const fakeGitSrc = `package main

import (
	"fmt"
 "path/filepath"
	"os"
	"strings"
)

func setting(name string)string{
 b,_:=os.ReadFile(filepath.Join(filepath.Dir(os.Args[0]),name))
 return string(b)
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		os.Exit(2)
	}
	switch args[0] {
	case "status":
		if setting("FAKE_GIT_DIRTY") == "1" {
			fmt.Println(" M modified.go")
		}
	case "rev-parse":
		target := args[len(args)-1]
		target = strings.TrimSuffix(target, "^{commit}")
		if target == "unknown" {
			fmt.Fprintln(os.Stderr, "fatal: Needed a single revision")
			os.Exit(128)
		}
		fmt.Println("0123456789abcdef0123456789abcdef01234567")
	case "rev-list":
		fmt.Println("0123456789abcdef0123456789abcdef01234567")
	case "push":
		logPath := setting("FAKE_GIT_LOG")
		if logPath != "" {
			f, _ := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
			_, _ = fmt.Fprintln(f, strings.Join(args, " "))
			_ = f.Close()
		}
		if setting("FAKE_GIT_PUSH_FAIL") == "1" {
			fmt.Fprintln(os.Stderr, "push failed")
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unexpected git args: %v\n", args)
		os.Exit(2)
	}
}
`

const fakeSSHSrc = `package main

import (
	"archive/tar"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func setting(name string)string{
 b,_:=os.ReadFile(filepath.Join(filepath.Dir(os.Args[0]),name))
 return string(b)
}

func main() {
	args := os.Args[1:]
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "missing ssh args")
		os.Exit(255)
	}
	remoteCmd := args[len(args)-1]
	stateDir := setting("FAKE_SSH_STATE")
	script, _ := io.ReadAll(os.Stdin)

	switch {
	case remoteCmd == "umask 077 && exec '/srv/queue tool'":
		var job struct {
			Mode, Name, Command, SHA string
			History []string
			Cores, Timeout int
		}
		if json.Unmarshal(script, &job) != nil { os.Exit(90) }
		f, _ := os.OpenFile(filepath.Join(stateDir, "calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		fmt.Fprintln(f, job.Mode)
		f.Close()
		if setting("drop") == "yes" { os.Exit(255) }
		const sha = "0123456789abcdef0123456789abcdef01234567"
		switch job.Mode {
		case "probe":
			if len(job.History) != 1 || job.History[0] != sha { os.Exit(91) }
			switch setting("probe") {
			case "deny": os.Exit(19)
			case "unknown": fmt.Println(strings.Repeat("a",40))
			default: fmt.Println(sha)
			}
		case "status":
			switch job.Name {
			case "absent": fmt.Println("[pool] no such run"); os.Exit(4)
			case "bad": fmt.Println("[pool] wrong finished, exit 0")
			case "waiting": fmt.Println("[pool] waiting queued position 2, heartbeat 3 s ago")
			default: fmt.Println("[pool]",job.Name,"finished, exit 0 CPUs 4,5, heartbeat 2 s ago")
			}
			fmt.Println("commit",sha)
			fmt.Println("[pool] job finished, exit 77")
		case "sh", "start", "gate":
			if job.Name == "" || job.Cores != 2 || job.Timeout != 34 ||
				(job.Mode == "sh" && job.SHA != "") ||
				(job.Mode != "sh" && (job.SHA != sha || !strings.Contains(job.Command, sha))) ||
				strings.Contains(job.Command, "export GOMAXPROCS") { os.Exit(92) }
			os.WriteFile(filepath.Join(stateDir, "job"), []byte(job.Command), 0600)
			fmt.Println("[pool]", job.Name, "queued position 1, 2 cores free")
			if job.Mode == "sh" { fmt.Fprintln(os.Stderr,"refused"); os.Exit(19) }
			if job.Mode == "gate" && !strings.Contains(job.Command, "bin/bge") { os.Exit(124) }
		default: os.Exit(93)
		}
	case strings.Contains(remoteCmd, "tar -C ") && strings.Contains(remoteCmd, "-cf -"):
		if setting("FAKE_SSH_MISSING") == "1" {
			fmt.Fprintln(os.Stderr, "[remote] no such run")
			os.Exit(4)
		}
		tw := tar.NewWriter(os.Stdout)
		writeFile := func(name, content string) {
			_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))})
			_, _ = tw.Write([]byte(content))
		}
		commit, exit := "0123456789abcdef0123456789abcdef01234567", "0"
		if setting("swap") == "commit" { commit = strings.Repeat("f",40) }
		if setting("swap") == "exit" { exit = "1" }
		writeFile("commit", commit+"\n")
		writeFile("exit", exit+"\n")
		writeFile("log", "hello from remote\n")
		writeFile("out/result.txt", "artifact-ok\n")
		writeFile("out/evidence/plan.json", "{}\n")
		_ = tw.Close()
	case strings.Contains(remoteCmd, "tar -C ") && strings.Contains(remoteCmd, "-xf -"):
		if stateDir != "" {
			tr := tar.NewReader(strings.NewReader(string(script)))
			var names []string
			for {
				hdr, err := tr.Next()
				if err != nil {
					break
				}
				names = append(names, hdr.Name)
			}
			_ = os.WriteFile(filepath.Join(stateDir, "inputs.list"), []byte(strings.Join(names, "\n")), 0o644)
		}
		fmt.Println("4.0K")
	case remoteCmd == "bash -s":
		s := string(script)
		if stateDir != "" {
			_ = os.WriteFile(filepath.Join(stateDir, "last_script.sh"), script, 0o644)
		}
		if strings.Contains(s, "already exists") {
			name := setting("FAKE_EXISTING_RUN")
			if name != "" && strings.Contains(s, "/"+name) {
				fmt.Fprintf(os.Stderr, "[remote] run %s already exists\n", name)
				os.Exit(3)
			}
			fmt.Println("[remote] started demo-1 at 0123456789ab pid 4242")
			return
		}
		if strings.Contains(s, "dead without exit code") {
			if setting("FAKE_SSH_MISSING") == "1" {
				fmt.Println("[remote] no such run")
				os.Exit(4)
			}
			fmt.Println("[remote] finished, exit 0")
			fmt.Println("commit 0123456789ab, log 2 lines, out 8K")
			fmt.Println("line one")
			fmt.Println("line two")
			return
		}
		fmt.Fprintln(os.Stdout, "stream-stdout")
		fmt.Fprintln(os.Stderr, "stream-stderr")
		if rcStr := setting("FAKE_SSH_EXIT"); rcStr != "" {
			rc, _ := strconv.Atoi(rcStr)
			os.Exit(rc)
		}
	default:
		fmt.Fprintf(os.Stderr, "unexpected remote command: %s\n", remoteCmd)
		os.Exit(255)
	}
}
`

func TestIntegrationWithFakeBinaries(t *testing.T) {
	fakeGit := buildFakeBinary(t, "fakegit", fakeGitSrc)
	fakeSSH := buildFakeBinary(t, "fakessh", fakeSSHSrc)
	stateDir := t.TempDir()
	gitLog := filepath.Join(stateDir, "git.log")
	repoDir := t.TempDir()

	set := func(k, v string) {
		for _, bin := range []string{fakeGit, fakeSSH} {
			put(t, filepath.Join(filepath.Dir(bin), k), v)
		}
	}
	set("FAKE_SSH_STATE", stateDir)
	set("FAKE_GIT_LOG", gitLog)

	cfg := Config{
		Host:          "fake.invalid",
		RepoPath:      "/srv/fake/repo.git",
		WorkRoot:      "/srv/fake/wt",
		RunsRoot:      "/srv/fake/runs",
		InputsRoot:    "/srv/fake/inputs",
		GitRemote:     "fake-remote",
		InputPatterns: []string{"data/**"},
		DenyPatterns:  []string{"**/skip/**"},
		SSHBinary:     fakeSSH,
		GitBinary:     fakeGit,
		Width:         6,
	}

	ctx := context.Background()

	// 1. gate streams stdout/stderr and propagates non-zero exit code.
	set("FAKE_SSH_EXIT", "42")
	var out, errBuf bytes.Buffer
	r := New(cfg, repoDir, &out, &errBuf)
	code, err := r.Gate(ctx, "HEAD", []string{"echo", "hi"})
	if err != nil {
		t.Fatalf("Gate error: %v", err)
	}
	if code != 42 {
		t.Errorf("Gate exit code = %d, want 42", code)
	}
	if !strings.Contains(out.String(), "stream-stdout") || !strings.Contains(errBuf.String(), "stream-stderr") {
		t.Errorf("streaming mismatch: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
	pushed, err := os.ReadFile(gitLog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pushed), "fake-remote 0123456789abcdef0123456789abcdef01234567:refs/gate/0123456789abcdef0123456789abcdef01234567") {
		t.Errorf("unexpected git push log: %s", pushed)
	}
	set("FAKE_SSH_EXIT", "")

	// 2. gate refuses dirty tree and unknown commit.
	set("FAKE_GIT_DIRTY", "1")
	if code, err := r.Gate(ctx, "HEAD", []string{"true"}); err == nil || code == 0 {
		t.Errorf("expected dirty tree refusal, got (%d, %v)", code, err)
	}
	set("FAKE_GIT_DIRTY", "")
	if code, err := r.Gate(ctx, "unknown", []string{"true"}); err == nil || code == 0 {
		t.Errorf("expected unknown commit refusal, got (%d, %v)", code, err)
	}

	// 3. start succeeds for new name, refuses existing name.
	out.Reset()
	errBuf.Reset()
	code, err = r.Start(ctx, "demo-1", "HEAD", []string{"sleep 1 && echo ok"})
	if err != nil || code != 0 {
		t.Fatalf("Start failed: (%d, %v) stderr=%s", code, err, errBuf.String())
	}
	if !strings.Contains(out.String(), "started demo-1") {
		t.Errorf("Start output = %q", out.String())
	}
	set("FAKE_EXISTING_RUN", "demo-1")
	errBuf.Reset()
	code, err = r.Start(ctx, "demo-1", "HEAD", []string{"true"})
	if err != nil || code != 3 {
		t.Errorf("duplicate Start = (%d, %v), want exit 3", code, err)
	}
	set("FAKE_EXISTING_RUN", "")

	// 4. status parsing for finished and missing runs.
	out.Reset()
	st, code, err := r.Status(ctx, "demo-1")
	if err != nil || code != 0 {
		t.Fatalf("Status failed: (%d, %v)", code, err)
	}
	if st.State != StateFinished || st.ExitCode == nil || *st.ExitCode != 0 || st.LogLines != 2 {
		t.Errorf("unexpected Status: %+v", st)
	}
	set("FAKE_SSH_MISSING", "1")
	st, code, err = r.Status(ctx, "nope")
	if err != nil || code != 4 || st.State != StateMissing {
		t.Errorf("missing Status = (%+v, %d, %v)", st, code, err)
	}
	set("FAKE_SSH_MISSING", "")

	// 5. fetch extracts allowed artifacts.
	fetchDir := filepath.Join(t.TempDir(), "fetched")
	code, err = r.Fetch(ctx, "demo-1", fetchDir)
	if err != nil || code != 0 {
		t.Fatalf("Fetch failed: (%d, %v)", code, err)
	}
	gotArt, err := os.ReadFile(filepath.Join(fetchDir, "out", "result.txt"))
	if err != nil || string(gotArt) != "artifact-ok\n" {
		t.Errorf("fetched artifact = (%q, %v)", gotArt, err)
	}

	// 6. inputs syncs matching files and blocks denied/secret files.
	write := func(rel string) {
		full := filepath.Join(repoDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("data/good.txt")
	write("data/.env.local")
	write("data/secret.pem")
	write("data/skip/ignored.txt")

	out.Reset()
	code, err = r.Inputs(ctx)
	if err != nil || code != 0 {
		t.Fatalf("Inputs failed: (%d, %v)", code, err)
	}
	rawList, err := os.ReadFile(filepath.Join(stateDir, "inputs.list"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(rawList)) != "data/good.txt" {
		t.Errorf("Inputs transferred %q, want only data/good.txt", string(rawList))
	}

	// Verify tar helper handles non-empty stdin/stdout cleanly via RunCLI too.
	out.Reset()
	errBuf.Reset()
	cliCode := RunCLI([]string{
		"-ssh", fakeSSH,
		"-git", fakeGit,
		"-host", "fake.invalid",
		"-repo-dir", repoDir,
		"-runs-root", "/srv/fake/runs",
		"status", "demo-1",
	}, &out, &errBuf)
	if cliCode != 0 {
		t.Errorf("RunCLI status exit = %d stderr=%s", cliCode, errBuf.String())
	}
}
