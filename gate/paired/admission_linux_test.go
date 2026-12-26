package paired

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
)

// Opt in only on the queue host. Replace the SSH hop with a local pipe,
// leaving the installed adapter, commit checks, native builds and CPU
// placement intact. These are synthetic Linux peer windows, never a pair.
func TestQueuedNative(t *testing.T) {
	queue := os.Getenv("BGE_PEER_QUEUE")
	if queue == "" {
		t.Skip("requires a local queue and clean committed source")
	}
	if os.Geteuid() == 0 || os.Getenv("BGE_OUT") != "" {
		t.Fatal("refusing privileged or nested queue submission")
	}
	root := os.Getenv("BGE_PEER_ROOT")
	client := os.Getenv("BGE_PEER_CLIENT")
	if !filepath.IsAbs(root) || !filepath.IsAbs(client) || !filepath.IsAbs(queue) {
		t.Fatal("use absolute fixture paths")
	}
	scratch := t.TempDir()
	ssh := join(scratch, "ssh")
	must(t, os.WriteFile(ssh, []byte("#!/bin/bash\nexec bash -c \"${!#}\"\n"), 0700))
	siteFor := func(seconds int) (remoteSite, string) {
		file := join(scratch, "config-"+number(seconds))
		cfg := map[string]any{"host": "local.invalid", "queueCommand": queue, "width": 4, "timeout": seconds, "repoPath": join(root, "repo.git"), "runsRoot": join(root, "runs"), "sshBinary": ssh}
		must(t, bridge.WriteNew(file, bytesOf(cfg)))
		r, d, err := site(file)
		must(t, err)
		cli := r.Transport.(remoteCLI)
		cli.binary = client
		r.Transport = cli
		if r.waitBudget() != time.Duration(seconds)*time.Second+time.Minute {
			t.Fatal("queue deadline")
		}
		return r, d
	}
	r, d := siteFor(900)
	pin, err := exec.Command("git", "rev-parse", "HEAD").Output()
	must(t, err)
	count := 128
	m := example(t, count, count)
	m.Windows.Revision = strings.TrimSpace(string(pin))
	m.Plan.LinuxWidth = 4
	m, _, err = prepare(adapter(), m.Plan, m.Scope, d, m.Windows)
	must(t, err)
	t.Log("build", m.Origin)
	m.Linux, err = r.buildPeer(m, "bge/cmd/bge")
	must(t, err)
	must(t, m.validate())
	must(t, r.install(m))
	var n Native
	must(t, r.native(m, "identity", nil, &n))
	if n != m.Linux {
		t.Fatal("changed Linux identity")
	}
	l := launch{m.Job, 0, count, Snapshot{}}
	name := jobName(m, l)
	t.Log("admit", name)
	ack, err := r.launchPeer(m, l)
	must(t, err)
	if ack.State.Closed {
		t.Fatal("no active worker observed")
	}
	p, err := r.peer(m, l, ack, false)
	must(t, err)
	job := join(r.root, name)
	if p.Now.State.Closed || !bridge.Absent(join(job, "exit")) || string(bridge.Small(join(job, "cpus"))) != p.CPUs+"\n" {
		t.Fatal("released active lease")
	}
	path := join(r.dir(m.Origin), "run")
	status, err := run.Observe(path, nil)
	must(t, err)
	if status.State.Closed || !continuity(p.Now, status, 0, count) {
		t.Fatal("wrong live identity")
	}
	t.Log("active on CPUs", p.CPUs)
	p, err = r.peer(m, l, ack, true)
	must(t, err)
	if p.Now.State.Status != run.Stopped || p.Now.State.Completed >= count {
		t.Fatal("expected partial stop")
	}
	t.Log("acknowledged and closed at", p.Now.State.Completed)
	var prev measurement
	must(t, r.native(m, "measure", nil, &prev))
	if prev.Snapshot.Native != p.Now {
		t.Fatal("stop closure changed")
	}
	l = launch{nonce(), p.Now.State.Completed, count, prev.Snapshot}
	t.Log("resume", jobName(m, l))
	ack, err = r.launchPeer(m, l)
	must(t, err)
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); {
		p, err = r.peer(m, l, ack, false)
		must(t, err)
		if p.Now.State.Closed {
			break
		}
		time.Sleep(time.Second)
	}
	if !p.Now.State.Closed || p.Now.State.Status != run.Done || p.Now.State.Completed != count {
		t.Fatal("unfinished window")
	}
	var final measurement
	must(t, r.native(m, "measure", nil, &final))
	if final.Snapshot.Native != p.Now {
		t.Fatal("completion changed")
	}
	ret := Return{Attempt: l.Attempt, Manifest: hash(m), Linux: final.Snapshot}
	cache, dest := join(scratch, "cache"), join(scratch, "peer")
	must(t, r.fetch(m, cache, dest, ret, final.Size))
	_, err = inspect(m, m.Linux, []Snapshot{prev.Snapshot, final.Snapshot}, join(dest, "out/run.tar"), io.Discard)
	must(t, err)
	t.Log("verified closed Linux history and downloaded archive", count, "units")
}

// Use a named foreground shell so checkout latency cannot consume the
// entire timeout. The scheduler still owns the process group and timeout.
func TestQueuedTimeout(t *testing.T) {
	if file := os.Getenv("BGE_TIMEOUT_MANIFEST"); file != "" {
		var m Manifest
		must(t, load(file, &m))
		must(t, admit(m, bytesOf(launch{m.Job, 0, len(m.Plan.Seeds), Snapshot{}}), io.Discard))
		t.Fatal("timeout helper finished unexpectedly")
	}
	queue := os.Getenv("BGE_PEER_QUEUE")
	root := os.Getenv("BGE_PEER_ROOT")
	if queue == "" {
		t.Skip("requires a private local four-core queue")
	}
	if os.Geteuid() == 0 || os.Getenv("BGE_OUT") != "" {
		t.Fatal("refusing privileged or nested queue submission")
	}
	if !filepath.IsAbs(root) || !filepath.IsAbs(queue) {
		t.Fatal("use absolute fixture paths")
	}
	m := example(t, 2000, 2000)
	dir := nativeWorker(t, &m)
	m.Linux.Runner = join(dir, "gaterun")
	must(t, exec.Command("go", "build", "-p", "4", "-o", m.Linux.Runner, "./cmd/queueworker").Run())
	m.Linux.Worker = bridge.ArchiveHash(m.Linux.Runner)
	m.Plan.LinuxWidth = 4
	raw, err := m.tracePlan()
	must(t, err)
	m.Trace = bridge.Sum(raw)
	file := join(dir, "manifest")
	must(t, bridge.WriteNew(file, bytesOf(m)))
	if !safeRoot.MatchString(file) || !safeRoot.MatchString(m.Linux.Executable) {
		t.Fatal("unsupported temporary path")
	}
	name := jobName(m, launch{m.Job, 0, len(m.Plan.Seeds), Snapshot{}})
	command := "export BGE_TIMEOUT_MANIFEST=" + file + "; exec " + m.Linux.Executable + " -test.run=^TestQueuedTimeout$"
	spec := map[string]any{"mode": "sh", "name": name, "command": command, "cores": 4, "timeout": 10, "sha": ""}
	cmd := exec.CommandContext(t.Context(), queue)
	cmd.Stdin = strings.NewReader(string(bytesOf(spec)))
	err = cmd.Run()
	if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 124 {
		t.Fatal("expected exit 124", err)
	}
	job := join(join(root, "runs"), name)
	var p peerPulse
	b := bridge.Small(join(job, "out/pulse"))
	if json.Unmarshal(b, &p) != nil || p.Now.State.Closed || p.Now.State.Status != run.Running || p.Now.State.Completed < 1 {
		t.Fatal("timeout did not interrupt active work")
	}
	path := join(dir, "run")
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		st, e := run.Status(path)
		if e == nil && st.Status == run.Failed && st.Closed && st.PID == p.First.State.PID {
			_, err = freeze(path, io.Discard)
			deny(t, err)
			t.Log(name, "exit 124 after", p.Now.State.Completed, "units, failed and closed, freeze denied")
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("native tree survived timeout")
}
