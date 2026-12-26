package remote

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQueueConfig(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.json")
	env := map[string]string{"BGE_REMOTE_CONFIG": file}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	for _, bad := range []string{`""`, "null", "true", "42"} {
		put(t, file, `{"host":"local","queueCommand":`+bad+`}`)
		if _, err := LoadConfig(Overrides{}, lookup); err == nil {
			t.Error("accepted", bad)
		}
	}
	put(t, file, `{"host":"local","queueCommand":"/opt/pool","width":2,"timeout":123,"runsRoot":"/runs","repoPath":"/repo"}`)
	c, err := LoadConfig(Overrides{}, lookup)
	if err != nil || c.QueueCommand != "/opt/pool" || c.Timeout != 123 {
		t.Fatal(c, err)
	}
	for _, sub := range []string{"gate", "start", "sh", "status", "fetch"} {
		if err := c.Validate(sub); err != nil {
			t.Fatal(sub, err)
		}
	}
	env["BGE_REMOTE_QUEUE_COMMAND"] = "/bin/pool"
	env["BGE_REMOTE_TIMEOUT"] = "45"
	e, err := LoadConfig(Overrides{}, lookup)
	if err != nil || e.QueueCommand != "/bin/pool" || e.Timeout != 45 {
		t.Fatal(e, err)
	}
	exe, timeout := "/srv/pool", 678
	f, err := LoadConfig(Overrides{QueueCommand: &exe, Timeout: &timeout}, lookup)
	if err != nil || f.QueueCommand != exe || f.Timeout != timeout {
		t.Fatal(f, err)
	}
	exe = ""
	if _, err := LoadConfig(Overrides{QueueCommand: &exe}, lookup); err == nil {
		t.Error("cleared admission")
	}
	for _, bad := range []string{"pool", "/srv/../pool", "/srv/pool\nrun", "/"} {
		x := c
		x.QueueCommand = bad
		if x.Validate("sh") == nil {
			t.Error("unsafe queue path", bad)
		}
	}
	for _, bad := range []int{-1, 0, 49} {
		x := c
		x.Width = bad
		if x.Validate("gate") == nil {
			t.Error("bad width", bad)
		}
	}
	c.Timeout = 604801
	if c.Validate("start") == nil {
		t.Error("accepted oversized timeout")
	}
	c.Timeout = 0
	c.Env = map[string]string{"TMPDIR": "/tmp"}
	if c.Validate("sh") == nil {
		t.Error("overrode queue scratch")
	}
	c = testConfig()
	c.QueueCommand = "/opt/pool"
	_, sh := BuildShellScript(c, []string{"true"})
	_, gate := BuildGateScript(c, testSHA, []string{"true"})
	_, start := BuildStartScript(c, "job", testSHA, []string{"true"})
	_, status := BuildStatusScript(c, "job")
	if sh == nil || gate == nil || start == nil || status == nil {
		t.Error("generated direct script for queued host")
	}
}

func TestQueueHelp(t *testing.T) {
	t.Setenv("BGE_REMOTE_CONFIG", filepath.Join(t.TempDir(), "absent"))
	var buf bytes.Buffer
	if rc := RunCLI([]string{"--help"}, &buf, &buf); rc != 0 {
		t.Fatal(rc)
	}
	for _, s := range []string{"--remote", "queueCommand", "BGE_REMOTE_CONFIG", "-width", "-timeout", "-queue-command", "gate", "start", "status", "fetch", "sh"} {
		if !strings.Contains(buf.String(), s) {
			t.Error("missing", s)
		}
	}
}

func TestQueueStatus(t *testing.T) {
	for s, want := range map[string]RunState{
		"running CPUs 2,3, heartbeat 6 s ago":                     StateRunning,
		"running, heartbeat 64 s ago":                             StateStale,
		"dead without exit code":                                  StateDead,
		"finished, exit 124 CPUs 3, heartbeat 100 s ago":          StateFinished,
		"queued position 4 last hold pressure, heartbeat 1 s ago": StateQueued,
		"queued position 4 last hold I/O pressure, running=4, lanes=2, heartbeat 1 s ago, io some avg10=31.25%, running=4, lanes=2, cpu_limit=54": StateQueued,
		"running CPUs 2,3, heartbeat 6 s ago, io some avg10=unknown, running=1, lanes=54, cpu_limit=54":                                           StateRunning,
		"running CPUs 2,3, heartbeat 64 s ago, io some avg10=100.00%, running=1, lanes=2, cpu_limit=54":                                           StateStale,
	} {
		st := ParseStatus("job", "[pool] job "+s+"\r\ncommit shell\r\nfake\n")
		if st.State != want || st.Commit != "shell" || len(st.Tail) != 1 || want == StateFinished && (st.ExitCode == nil || *st.ExitCode != 124) {
			t.Error(st)
		}
		if want == StateQueued && (st.HeartbeatAgeSec == nil || *st.HeartbeatAgeSec != 1 || st.Position != 4) {
			t.Error("hold obscured heartbeat", st)
		}
	}
	for _, extra := range []string{"", "101.00%", "unknown, running=0, lanes=2, cpu_limit=54, exit 0"} {
		if _, ok := parseQueueStatus("job", "[pool] job finished, exit 0, io some avg10="+extra+"\ncommit shell\n"); ok {
			t.Fatal("accepted malformed queue suffix")
		}
	}
	head := "[pool] job finished, exit 125 CPUs 2,3, heartbeat 0 s ago, io some avg10=0.75%, running=2, lanes=54, cpu_limit=54"
	st := ParseStatus("job", head+"\ncommit shell\n")
	m := assigned.FindStringSubmatch(QueueControlLine(head))
	if st.ExitCode == nil || *st.ExitCode != 125 || m == nil || m[1] != "2,3" {
		t.Fatal("lost subreaper failure or CPU assignment")
	}
}

func TestQueueFakeTransport(t *testing.T) {
	git := buildFakeBinary(t, "gittool", fakeGitSrc)
	ssh := buildFakeBinary(t, "sshtool", fakeSSHSrc)
	state := t.TempDir()
	set := func(bin, k, v string) { put(t, filepath.Join(filepath.Dir(bin), k), v) }
	set(ssh, "FAKE_SSH_STATE", state)
	set(git, "FAKE_GIT_LOG", filepath.Join(state, "push"))
	cfg := Config{Host: "pool.invalid", QueueCommand: "/srv/queue tool", RepoPath: "/repo", RunsRoot: "/runs", Width: 2, Timeout: 34, GitBinary: git, SSHBinary: ssh}
	var out, errs bytes.Buffer
	r := New(cfg, t.TempDir(), &out, &errs)
	ctx := t.Context()
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(state, name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r\n", "\n")
	}
	newDir := func() string { return filepath.Join(t.TempDir(), "files") }
	set(git, "FAKE_GIT_DIRTY", "1")
	if rc, err := r.Gate(ctx, "HEAD", []string{"false"}); rc == 0 || err == nil {
		t.Fatal("accepted dirty checkout")
	}
	set(git, "FAKE_GIT_DIRTY", "")
	if rc, err := r.Start(ctx, "job", "unknown", []string{"true"}); rc == 0 || err == nil {
		t.Fatal("accepted unknown commit")
	}
	if _, err := os.Stat(filepath.Join(state, "calls")); !os.IsNotExist(err) {
		t.Fatal("contacted queue before resolving source")
	}
	for _, v := range []string{"deny", "unknown"} {
		set(ssh, "probe", v)
		if rc, err := r.Gate(ctx, "HEAD", []string{"true"}); rc == 0 || err == nil {
			t.Fatal("ignored probe", v)
		}
	}
	set(ssh, "probe", "")
	if rc, err := r.Shell(ctx, []string{"true"}); rc != 19 || err != nil || !strings.Contains(errs.String(), "refused") {
		t.Fatal(rc, err, errs.String())
	}
	if rc, err := r.Gate(ctx, "HEAD", []string{"sleep 1"}); rc != 124 || err != nil {
		t.Fatal(rc, err)
	}
	if rc, err := r.Start(ctx, "job", "HEAD", []string{"echo", "$x; touch injected"}); rc != 0 || err != nil || !strings.Contains(read("job"), "'$x; touch injected'") {
		t.Fatal(rc, err)
	}
	if got := read("calls"); got != "probe\nprobe\nsh\nprobe\ngate\nprobe\nstart\n" {
		t.Fatal(got)
	}
	st, rc, err := r.Status(ctx, "waiting")
	if rc != 0 || err != nil || st.State != StateQueued || st.Position != 2 || st.HeartbeatAgeSec == nil || *st.HeartbeatAgeSec != 3 || st.ExitCode != nil {
		t.Fatal(st, rc, err)
	}
	if _, rc, err := r.Status(ctx, "bad"); rc == 0 || err == nil {
		t.Fatal("accepted another job")
	}
	set(ssh, "drop", "yes")
	if st, rc, _ := r.Status(ctx, "job"); rc != 255 || st.State == StateMissing {
		t.Fatal("lost connection treated as missing job", st, rc)
	}
	if rc, _ := r.Shell(ctx, []string{"true"}); rc != 255 || !strings.Contains(errs.String(), "status sh-") {
		t.Fatal("lost run name on disconnect", rc, errs.String())
	}
	set(ssh, "drop", "")
	for name, want := range map[string]int{"waiting": 5, "absent": 4, "job": 0} {
		if rc, err := r.Fetch(ctx, name, newDir()); rc != want {
			t.Fatal(name, rc, err)
		}
	}
	for _, swap := range []string{"commit", "exit", ""} {
		set(ssh, "swap", swap)
		dest := newDir()
		rc, err := r.GateEvidence(ctx, []string{"fast", "--game", "Example"}, dest)
		_, e := os.Stat(dest)
		if swap != "" {
			if rc == 0 || err == nil || !os.IsNotExist(e) {
				t.Fatal("published mismatched", swap, rc, err)
			}
		} else if _, e := os.Stat(filepath.Join(dest, "plan.json")); rc != 0 || err != nil || e != nil {
			t.Fatal(rc, err, e)
		}
	}
	for _, path := range []string{"push", "last_script.sh"} {
		if _, err := os.Stat(filepath.Join(state, path)); !os.IsNotExist(err) {
			t.Fatal("direct fallback", path)
		}
	}
}
