package remote

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Use the actual fixed file control over a loopback SSH shim. The adapter
// only accepts status, so a CPU submission cannot satisfy any assertion.
func TestPeerPulse(t *testing.T) {
	root := t.TempDir()
	name := "pair-" + strings.Repeat("a", 24)
	job := filepath.Join(root, name)
	out := filepath.Join(job, "out")
	if err := os.MkdirAll(out, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	ssh, queue := filepath.Join(root, "ssh"), filepath.Join(root, "queue")
	write(ssh, "#!/bin/bash\nexec bash -c \"${!#}\"\n", 0700)
	write(queue, "#!/bin/bash\ngrep -q '\"mode\":\"status\"' || exit 42\ncat \"$0.reply\"\n", 0700)
	write(filepath.Join(job, "commit"), testSHA+"\n", 0600)
	var output bytes.Buffer
	r := New(Config{QueueCommand: queue, RunsRoot: root, Host: "local.invalid", SSHBinary: ssh}, "", &output, io.Discard)
	reply := func(header, pin, log string) {
		write(queue+".reply", "[pool] "+name+" "+header+"\ncommit "+pin+"\n"+log, 0600)
	}
	call := func(stop string, ok bool, want string) {
		t.Helper()
		output.Reset()
		code, err := r.pulse(t.Context(), name, testSHA, stop)
		if (code == 0 && err == nil) != ok || output.String() != want {
			t.Fatalf("unexpected pulse result code %d, length %d", code, output.Len())
		}
	}
	live := "running CPUs 2,3, heartbeat 1 s ago, io some avg10=0.25%, running=1, lanes=54, cpu_limit=54"
	finished := "finished, exit 0 CPUs 2,3, heartbeat 2 s ago, io some avg10=unknown, running=0, lanes=54, cpu_limit=54"
	stop := strings.Repeat("1", 64)
	body := "{}"
	path := filepath.Join(out, "pulse")
	reply("queued position 1 last hold pressure, heartbeat 1 s ago", testSHA, "")
	call("", true, "queued\n")
	call(stop, false, "")
	reply(live, testSHA, "")
	call("", true, "running 2,3\n\n")
	write(path, body, 0600)
	call("../bad", false, "")
	call(stop, true, "running 2,3\n{}\n")
	if st, e := os.Stat(filepath.Join(out, "stop-"+stop)); e != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		t.Fatal("missing private boundary")
	}
	call(stop, false, "")
	past := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	call("", false, "")
	digest := fmt.Sprintf("%x\n", sha256.Sum256([]byte(body)))
	reply(finished, testSHA, digest)
	call("", true, "finished 2,3\n{}\n")
	call(stop, false, "")
	reply(strings.Replace(finished, "exit 0", "exit 124", 1), testSHA, digest)
	call("", false, "")
	reply(strings.Replace(finished, "exit 0", "exit 125", 1), testSHA, digest)
	call("", false, "")
	reply(finished, strings.Repeat("9", 40), digest)
	call("", false, "")
	reply(finished, testSHA, digest+digest)
	call("", false, "")
	reply(finished, testSHA, digest)
	write(path, "[]", 0600)
	call("", false, "")
	write(path, body, 0600)
	if err := os.Link(path, path+".alias"); err != nil {
		t.Fatal(err)
	}
	call("", false, "")
}
