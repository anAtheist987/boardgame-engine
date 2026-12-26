package paired

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/remote"
	"bge.invalid/engine/gate/run"
)

// Transport is the narrow process boundary to the separately built remote
// runner. No host, login, checkout or extraction logic lives here.
type Transport interface {
	Call(args ...string) (string, error)
}
type remoteCLI struct {
	binary, config, digest string
	queue                  bool
	timeout                time.Duration
}

func (r remoteCLI) queued() bool { return r.queue }

// A queued shell call includes its admission and exit lines. Strip only
// a matching pair. Neither line is part of the native JSON response.
func shellReply(s string) (string, error) {
	first, body, ok := strings.Cut(s, "\n")
	first = remote.QueueControlLine(first)
	m := regexp.MustCompile(`^\[([^\]]+)\] (sh-[a-zA-Z0-9]+) queued position [1-9][0-9]*, [0-9]+ cores free$`).FindStringSubmatch(first)
	if !ok || m == nil {
		return "", refused
	}
	body, ok = strings.CutSuffix(body, "["+m[1]+"] "+m[2]+" exit 0\n")
	if !ok {
		return "", refused
	}
	return body, nil
}

const responseLimit = 64 << 10

type replyBuffer struct{ bytes.Buffer }

func (b *replyBuffer) Write(data []byte) (int, error) {
	if len(data) > responseLimit-b.Len() {
		return 0, refused
	}
	return b.Buffer.Write(data)
}

// Suppress bytes.Buffer.ReadFrom so os/exec cannot bypass Write's bound.
func (b *replyBuffer) ReadFrom(src io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{b}, src)
}

func (r remoteCLI) Call(args ...string) (string, error) {
	if bridge.ArchiveHash(r.config) != r.digest {
		return "", refused
	}
	timeout := 5 * time.Minute
	if r.queue && args[0] == "sh" {
		timeout = r.timeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := run.Command(ctx, r.binary, append([]string{"--config", r.config}, args...)...)
	for _, s := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(s), "BGE_REMOTE_") {
			cmd.Env = append(cmd.Env, s)
		}
	}
	var b replyBuffer
	cmd.Stdout = &b
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("remote %s: %w", args[0], refused)
	}
	if r.queue && args[0] == "sh" {
		return shellReply(b.String())
	}
	return b.String(), nil
}

type remoteSite struct {
	Transport
	root string
}

var safeRoot = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)

func site(config string) (remoteSite, string, error) {
	var c struct {
		RunsRoot     string
		InputsRoot   string
		QueueCommand string
		Timeout      int
	}
	raw, err := os.ReadFile(config)
	exe, e := os.Executable()
	if err != nil || e != nil || len(raw) > 1<<20 || !decode(raw, &c, false) || !safeRoot.MatchString(c.RunsRoot) || strings.Contains(c.RunsRoot, "..") || c.InputsRoot != "" {
		return remoteSite{}, "", refused
	}
	if c.Timeout < 0 || c.Timeout > 604800 {
		return remoteSite{}, "", refused
	}
	if c.Timeout == 0 {
		c.Timeout = 86400
	}
	d := bridge.Sum(raw)
	return remoteSite{remoteCLI{join(filepath.Dir(exe), "bgeremote.exe"), config, d, c.QueueCommand != "", time.Duration(c.Timeout)*time.Second + time.Minute}, c.RunsRoot}, d, nil
}

func (r remoteSite) waitBudget() time.Duration {
	if cli, ok := r.Transport.(remoteCLI); ok && cli.queue {
		return cli.timeout
	}
	return 5 * time.Minute
}

func (r remoteSite) queued() bool {
	q, ok := r.Transport.(interface{ queued() bool })
	return ok && q.queued()
}

var pairName = regexp.MustCompile(`^pair-[a-f0-9]{24}$`)

// Each start gets an isolated checkout and an exclusive reservation in the
// remote runner. Neither side mutates an existing checkout. Match the exact
// dispatch ACK before doing anything else, including polling.
func (r remoteSite) job(name, pin, command string) (string, error) {
	if err := r.begin(name, pin, command); err != nil {
		return "", err
	}
	return r.wait(name, pin)
}

func (r remoteSite) begin(name, pin, command string) error {
	if !bridge.PinRE.MatchString(pin) || !pairName.MatchString(name) {
		return refused
	}
	s, err := r.Call("start", name, pin, "--", command)
	ack := "^\\[remote\\] started " + name + " at " + pin[:12] + " pid [1-9][0-9]*\\n$"
	if r.queued() {
		line, tail, ok := strings.Cut(s, "\n")
		if !ok || tail != "" {
			return refused
		}
		s = remote.QueueControlLine(line) + "\n"
		ack = `^\[[^\]\n]+\] ` + name + ` queued position [1-9][0-9]*, [0-9]+ cores free\n$`
	}
	if err != nil || !regexp.MustCompile(ack).MatchString(s) {
		return fmt.Errorf("transport acknowledgement: %w", refused)
	}
	return nil
}

func (r remoteSite) wait(name, pin string) (string, error) {
	if !bridge.PinRE.MatchString(pin) || !pairName.MatchString(name) {
		return "", refused
	}
	meta := regexp.MustCompile("^commit " + pin[:12] + `, log ([0-9]+) lines, out [0-9.]+[A-Za-z]*$`)
	live := regexp.MustCompile(`^\[remote\] running, heartbeat ([0-9]|[1-5][0-9]|60) s ago$`)
	finished := regexp.MustCompile(`^\[remote\] finished, exit 0$`)
	if r.queued() {
		prefix := `^\[[^\]]+\] ` + name
		meta = regexp.MustCompile("^commit " + pin + "$")
		live = regexp.MustCompile(prefix + ` (queued position [1-9][0-9]*( last hold .*)?|running( CPUs [0-9,]+)?), heartbeat ([0-9]|[1-5][0-9]|60) s ago$`)
		finished = regexp.MustCompile(prefix + ` finished, exit 0( CPUs [0-9,]+)?(, heartbeat [0-9]+ s ago)?$`)
	}
	deadline := time.Now().Add(r.waitBudget())
	for time.Now().Before(deadline) {
		s, err := r.Call("status", name)
		lines := strings.Split(s, "\n")
		if r.queued() {
			lines[0] = remote.QueueControlLine(lines[0])
		}
		if err != nil || len(lines) < 3 || !meta.MatchString(lines[1]) || lines[len(lines)-1] != "" {
			return "", refused
		}
		if live.MatchString(lines[0]) {
			time.Sleep(time.Second)
			continue
		}
		if finished.MatchString(lines[0]) && len(lines) == 4 && (r.queued() || meta.FindStringSubmatch(lines[1])[1] == "1") {
			return lines[2], nil
		}
		return "", fmt.Errorf("transport completion: %w", refused)
	}
	return "", refused
}

func (r remoteSite) dir(origin string) string { return r.root + "/" + origin + "/native" }
func (r remoteSite) prepare(m Manifest) (Native, error) {
	pkg, err := mainPackage()
	if err != nil {
		return Native{}, err
	}
	// The runner clones into a fresh private source directory. Do not relink
	// mutable ignored inputs. Build both executables outside that directory.
	return r.buildPeer(m, pkg)
}

func (r remoteSite) buildPeer(m Manifest, pkg string) (Native, error) {
	worker := "bge.invalid/engine/gate/run/cmd/gaterun"
	width := m.Plan.LinuxWidth
	env := "export GOMAXPROCS=" + number(width)
	if r.queued() {
		worker = "bge.invalid/engine/gate/paired/cmd/queueworker"
		env = `test "$GOMAXPROCS" = ` + number(width)
	}
	cmd := fmt.Sprintf(`set -eu; %s; export GOPROXY=off GOTOOLCHAIN=local; d="$BGE_OUT/../native"; mkdir "$d"; go build -p %d -trimpath -buildvcs=true -tags=bge_test -o "$d/bge" %s; go build -p %d -trimpath -buildvcs=true -o "$d/gaterun" %s; "$d/bge" gate paired identity %s`, env, width, pkg, width, worker, m.Plan.Game)
	s, err := r.job(m.Origin, m.Windows.Revision, cmd)
	var n Native
	if err != nil {
		return n, err
	}
	if !bridge.Canonical([]byte(s), &n) || n.Executable != r.dir(m.Origin)+"/bge" || n.Runner != r.dir(m.Origin)+"/gaterun" {
		return n, refused
	}
	return n, nil
}

// Upload the compact freeze through the runner's shell API in bounded argv
// chunks. Interrupted writes cannot be installed or reused by a later job.
func (r remoteSite) install(m Manifest) error {
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	if _, err := z.Write(bytesOf(m)); err != nil || z.Close() != nil {
		return refused
	}
	data := base64.StdEncoding.EncodeToString(compressed.Bytes())
	dir := r.dir(m.Origin)
	for len(data) > 0 {
		n := min(12000, len(data))
		if s, e := r.Call("sh", "--", "cd "+dir+" && printf %s "+data[:n]+" >> manifest.tmp"); e != nil || s != "" {
			return refused
		}
		data = data[n:]
	}
	s, e := r.Call("sh", "--", "cd "+dir+" && set -C && base64 -d manifest.tmp | gzip -d > manifest && test $(sha256sum manifest | cut -c1-64) = "+hash(m))
	if e != nil || s != "" {
		return refused
	}
	return nil
}
func (r remoteSite) command(m Manifest, op string, input any) string {
	return "cd " + r.dir(m.Origin) + " && exec ./bge gate paired native " + m.Plan.Game + " " + hash(m) + " " + op + " " + base64.RawStdEncoding.EncodeToString(bytesOf(input))
}
func (r remoteSite) native(m Manifest, op string, input, output any) error {
	s, err := r.Call("sh", "--", r.command(m, op, input))
	if err != nil || !strings.HasSuffix(s, "\n") || !bridge.Canonical([]byte(strings.TrimSuffix(s, "\n")), output) {
		return fmt.Errorf("peer %s: %w", op, refused)
	}
	return nil
}

func transfer(dir, pin string, want Snapshot) error {
	if !bridge.ClosedTransfer(dir) || string(bridge.Small(join(dir, "commit"))) != pin+"\n" ||
		string(bridge.Small(join(dir, "exit"))) != "0\n" || string(bridge.Small(join(dir, "log"))) != hash(want)+"\n" ||
		!bytes.Equal(bridge.Small(join(dir, "out/receipt")), bytesOf(want)) ||
		bridge.ArchiveHash(join(dir, "out/run.tar")) != want.Archive {
		return refused
	}
	return nil
}

func export(root, dir string, want Snapshot) error {
	if !bridge.PrivateChild(dir, true) {
		return refused
	}
	f, err := os.OpenFile(join(dir, "run.tar"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	got, err := freeze(root, f)
	if f.Sync() != nil {
		err = refused
	}
	if f.Close() != nil || err != nil || got != want {
		return refused
	}
	return bridge.WriteNew(join(dir, "receipt"), bytesOf(got))
}

type launch struct {
	Attempt     string
	From, Limit int
	Previous    Snapshot
}

func start(root string, m Manifest, n Native, l launch) (run.Observation, error) {
	var zero run.Observation
	raw, err := m.tracePlan()
	if err != nil || bridge.Sum(raw) != m.Trace || !bridge.HashRE.MatchString(l.Attempt) || l.Limit > len(m.Plan.Seeds) || l.From >= l.Limit || l.From < 0 {
		return zero, refused
	}
	// Validate the bound again at the native execution point. A worker
	// below the barrier cannot receive a range spanning both windows.
	if l.From < m.Plan.Prefix && l.Limit != m.Plan.Prefix ||
		l.From >= m.Plan.Prefix && l.Limit != len(m.Plan.Seeds) {
		return zero, refused
	}
	prev := l.Previous.Native
	if l.Previous == (Snapshot{}) {
		if !bridge.Absent(root) || l.From != 0 || l.Attempt != m.Job {
			return zero, refused
		}
	} else {
		got, err := freeze(root, io.Discard)
		if err != nil || got != l.Previous || prev.State.Status != run.Stopped || prev.State.Completed != l.From {
			return zero, refused
		}
	}
	if err := bridge.WriteNew(join(filepath.Dir(root), "claim-"+hash(l.Previous)), bytesOf(l)); err != nil {
		return zero, refused
	}
	if err := run.StartWindow(root, m.schedule(n), run.Options{Worker: n.Runner}, run.Window{From: l.From, Limit: l.Limit, Previous: prev.Token}); err != nil {
		return zero, err
	}
	return run.Observe(root, nil)
}

func remoteNative(m Manifest, op string, raw []byte) (any, error) {
	root := join(filepath.Dir(m.Linux.Runner), "run")
	switch op {
	case "identity":
		return m.Linux, nil
	case "launch":
		var l launch
		if !bridge.Canonical(raw, &l) {
			return nil, refused
		}
		return start(root, m, m.Linux, l)
	case "observe":
		return run.Observe(root, nil)
	case "stop":
		var token string
		o, err := run.Observe(root, nil)
		if err != nil || !bridge.Canonical(raw, &token) || token != o.Token {
			return nil, refused
		}
		return run.Stop(root, 30*time.Second)
	case "freeze":
		return freeze(root, io.Discard)
	case "measure":
		var size byteCount
		snap, err := freeze(root, &size)
		return measurement{snap, int64(size)}, err
	case "export":
		var want Snapshot
		if !bridge.Canonical(raw, &want) || exportParts(root, os.Getenv("BGE_OUT"), want) != nil {
			return nil, refused
		}
		return hash(want), nil
	}
	return nil, refused
}
