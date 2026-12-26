package paired

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
	"bge.invalid/engine/gate/stream"
)

type launches struct{ Windows, Linux run.Observation }
type side struct {
	units                     []string
	history                   []Snapshot
	archive, stream, manifest string
}

func (s side) last() Snapshot {
	if len(s.history) == 0 {
		return Snapshot{}
	}
	return s.history[len(s.history)-1]
}
func (s side) count() int { return s.last().Native.State.Completed }

type controller struct {
	root        string
	remote      remoteSite
	m           Manifest
	dir, parent string
	w, l        side
	dispatch    Dispatch
	ack         launches
	seen        map[string]bool
	returns     []Return
}

func (c *controller) native() string { return join(c.root, "run") }

func load(path string, v any) error {
	if !bridge.PrivateChild(path, false) {
		return refused
	}
	b, err := os.ReadFile(path)
	if err != nil || !bridge.Canonical(b, v) {
		return refused
	}
	return nil
}
func (c *controller) open(a gate.Adapter, config string) error {
	if !bridge.Private(c.root) || load(join(c.root, "manifest"), &c.m) != nil {
		return refused
	}
	m := c.m
	raw, err := m.tracePlan()
	if err != nil || m.Trace != bridge.Sum(raw) || !bridge.PrivateChild(join(c.root, "plan.json"), false) || bridge.ArchiveHash(join(c.root, "plan.json")) != m.Trace || a.Game.ID != m.Plan.Game {
		return refused
	}
	local, err := identify(a)
	if err != nil || local != m.Windows || config != m.Remote {
		return refused
	}
	if err = c.history(); err != nil {
		return err
	}
	// The admitted peer binds both binary identities and the manifest to
	// its pulse. Never enqueue another job behind it to reopen the client.
	if c.admitted() {
		_, err = c.peerState(false)
		return err
	}
	var peer Native
	if err = c.remote.native(m, "identity", nil, &peer); err != nil {
		return err
	}
	if peer != m.Linux {
		return refused
	}
	return nil
}

func (c *controller) proposal(id string) Proposal {
	return Proposal{c.m, id, c.parent, c.w.count(), c.l.count()}
}

// Replay all completed attempts in order on every control operation. An
// unacknowledged dispatch never becomes a resumable interruption.
func (c *controller) history() error {
	c.returns = nil
	c.seen = map[string]bool{}
	for i := 0; ; i++ {
		c.dir = join(c.root, fmt.Sprintf("attempt-%06d", i))
		c.dispatch = Dispatch{}
		c.ack = launches{}
		if bridge.Absent(c.dir) {
			return nil
		}
		if !bridge.PrivateChild(c.dir, true) || load(join(c.dir, "dispatch"), &c.dispatch) != nil || load(join(c.dir, "ack"), &c.ack) != nil {
			return refused
		}
		d := c.dispatch
		p := d.Proposal
		if c.seen[p.Attempt] || hash(p) != hash(c.proposal(p.Attempt)) || p.check(d.Window) != nil {
			return refused
		}
		c.seen[p.Attempt] = true
		ready := join(c.dir, "ready")
		if bridge.Absent(ready) {
			return nil
		}
		var r Return
		if !bridge.PrivateChild(ready, true) || load(join(ready, "return"), &r) != nil || r.Attempt != p.Attempt || r.Parent != p.Parent || r.Manifest != hash(c.m) || r.Window != d.Window {
			return refused
		}
		if err := c.accept(ready, r, false); err != nil {
			return err
		}
		c.parent = hash(r)
		c.returns = append(c.returns, r)
	}
}

func (c *controller) frozen() (Snapshot, measurement, error) {
	local, err := freeze(c.native(), io.Discard)
	if err != nil {
		return Snapshot{}, measurement{}, fmt.Errorf("local closure: %w", err)
	}
	var peer measurement
	err = c.remote.native(c.m, "measure", nil, &peer)
	return local, peer, err
}

func (c *controller) verifyLast() error {
	w, l, err := c.frozen()
	if err != nil {
		return err
	}
	if w != c.w.last() || l.Snapshot != c.l.last() {
		return refused
	}
	return nil
}

func (c *controller) launch(a Authority, resume bool) error {
	if resume != (c.parent != "") || c.dispatch.Proposal.Attempt != "" {
		return refused
	}
	attempt := c.m.Job
	if resume {
		if err := c.verifyLast(); err != nil {
			return err
		}
		attempt = nonce()
	}
	if c.seen[attempt] {
		return refused
	}
	d, err := authorize(c.proposal(attempt), a)
	if err != nil {
		return err
	}
	// Exclusive reservation survives all subsequent failures, including a lost
	// acknowledgement from either side. A held peer is never dispatched.
	if os.Mkdir(c.dir, 0700) != nil || bridge.WriteNew(join(c.dir, "dispatch"), bytesOf(d)) != nil {
		return refused
	}
	win := d.Window
	if win.Linux < win.Limit {
		c.ack.Linux, err = c.remote.launchPeer(c.m, launch{attempt, win.Linux, win.Limit, c.l.last()})
		if err != nil {
			return err
		}
		if !live(c.ack.Linux, win.Linux, win.Limit) {
			return refused
		}
	}
	if win.Windows < win.Limit {
		c.ack.Windows, err = start(c.native(), c.m, c.m.Windows, launch{attempt, win.Windows, win.Limit, c.w.last()})
		if err != nil {
			return fmt.Errorf("local launch: %w", err)
		}
		if !live(c.ack.Windows, win.Windows, win.Limit) {
			return refused
		}
	}
	c.dispatch = d
	return bridge.WriteNew(join(c.dir, "ack"), bytesOf(c.ack))
}

func live(o run.Observation, from, limit int) bool {
	s := o.State
	return s.Generation == 1 && s.Completed >= from && s.Completed <= limit && s.Counter > 0 && s.PID > 0 && o.Birth != "" && o.Token != "" &&
		(s.Status == run.Running && !s.Closed || s.Closed && (s.Status == run.Stopped || s.Status == run.Done))
}

func continuity(start, now run.Observation, from, limit int) bool {
	return live(start, from, limit) && live(now, start.State.Completed, limit) && now.Birth == start.Birth && now.Token == start.Token && start.Seal.Plan == now.Seal.Plan &&
		start.State.PID == now.State.PID && start.Reserved == now.Reserved && start.State.Counter <= now.State.Counter && !now.State.Wall.Before(start.State.Wall) && (!start.State.Closed || start == now)
}

func (c *controller) status(out io.Writer) error {
	if c.dispatch.Proposal.Attempt == "" {
		if c.parent == "" {
			fmt.Fprintln(out, "prepared", hash(c.m))
			return nil
		}
		if err := c.verifyLast(); err != nil {
			return err
		}
		return c.report(out)
	}
	w, err := run.Observe(c.native(), nil)
	if err != nil {
		return err
	}
	var l run.Observation
	if c.admitted() {
		l, err = c.peerState(false)
	} else {
		err = c.remote.native(c.m, "observe", nil, &l)
	}
	if err != nil {
		return err
	}
	limit := c.dispatch.Window.Limit
	if !current(c.w, c.ack.Windows, w, limit) || !current(c.l, c.ack.Linux, l, limit) {
		return refused
	}
	fmt.Fprintf(out, "windows=%s/%d closed=%t linux=%s/%d closed=%t limit=%d\n", w.State.Status, w.State.Completed, w.State.Closed, l.State.Status, l.State.Completed, l.State.Closed, limit)
	return nil
}
func current(s side, ack, now run.Observation, limit int) bool {
	if s.count() == limit {
		return ack == (run.Observation{}) && now == s.last().Native
	}
	return continuity(ack, now, s.count(), limit)
}
func (c *controller) stop(target string) error {
	if c.dispatch.Proposal.Attempt == "" {
		return refused
	}
	var result run.StopResult
	var err error
	switch target {
	case "windows":
		o, e := run.Observe(c.native(), nil)
		if e != nil || o.Token != c.ack.Windows.Token || o.State.Closed {
			return refused
		}
		result, err = run.Stop(c.native(), 30*time.Second)
	case "linux":
		if c.ack.Linux.Token == "" {
			return refused
		}
		if c.admitted() {
			_, err = c.peerState(true)
			return err
		}
		err = c.remote.native(c.m, "stop", c.ack.Linux.Token, &result)
	default:
		return refused
	}
	if err != nil || !result.Acknowledged || !result.Closed {
		return refused
	}
	return nil
}

func (c *controller) fetch(out io.Writer) error {
	if c.dispatch.Proposal.Attempt == "" {
		return refused
	}
	var closed run.Observation
	if c.admitted() {
		var err error
		closed, err = c.peerState(false)
		if err != nil || !closed.State.Closed {
			return refused
		}
	}
	w, l, err := c.frozen()
	if err != nil {
		return err
	}
	if c.admitted() && l.Snapshot.Native != closed {
		return refused
	}
	d := c.dispatch
	r := Return{d.Proposal.Attempt, c.parent, hash(c.m), d.Window, w, l.Snapshot}
	if !current(c.w, c.ack.Windows, w.Native, d.Window.Limit) || !current(c.l, c.ack.Linux, r.Linux.Native, d.Window.Limit) {
		return refused
	}
	stage, err := os.MkdirTemp(c.dir, "pending-")
	if err != nil {
		return err
	}
	if !bridge.PrivateChild(stage, true) {
		return refused
	}
	if d.Window.Linux < d.Window.Limit {
		// Bound even the claimed freeze size by the same pinned member set
		// and per-file limit used by the independent tar inspector.
		files, e := records(c.m, c.m.Linux, append(c.l.history, r.Linux))
		members := int64(len(files) + r.Linux.Native.State.Completed)
		if e != nil || l.Size < 1024 || l.Size%512 != 0 || l.Size > 1024+members*(maxMember+512) {
			return refused
		}
		if err = c.remote.fetch(c.m, join(c.dir, "download"), join(stage, "peer"), r, l.Size); err != nil {
			return fmt.Errorf("peer transfer: %w", err)
		}
	}
	if d.Window.Windows < d.Window.Limit {
		dir := join(stage, "windows")
		if os.Mkdir(dir, 0700) != nil || export(c.native(), dir, w) != nil {
			return fmt.Errorf("local snapshot: %w", refused)
		}
	}
	if err = c.accept(stage, r, true); err != nil {
		return err
	}
	if err = c.verifyLast(); err != nil {
		return err
	}
	if !bridge.Private(c.root) || !bridge.PrivateChild(c.dir, true) || !bridge.PrivateChild(stage, true) || bridge.WriteNew(join(stage, "return"), bytesOf(r)) != nil {
		return refused
	}
	if err = os.Rename(stage, join(c.dir, "ready")); err != nil {
		return err
	}
	// Reopen the published snapshot before reporting any matching result.
	c.w, c.l, c.parent = side{}, side{}, ""
	if err = c.history(); err != nil {
		return err
	}
	return c.report(out)
}

func (c *controller) accept(dir string, r Return, write bool) error {
	if err := c.w.add(dir, c.m, c.m.Windows, r.Windows, c.ack.Windows, r.Window.Limit, write); err != nil {
		return fmt.Errorf("windows archive: %w", err)
	}
	if err := c.l.add(dir, c.m, c.m.Linux, r.Linux, c.ack.Linux, r.Window.Limit, write); err != nil {
		return fmt.Errorf("linux archive: %w", err)
	}
	if len(c.m.Plan.Checks) > 0 && !matchingPrefix(c.w, c.l) {
		return refused
	}
	return nil
}

func matchingPrefix(w, l side) bool {
	n := min(w.count(), l.count())
	return len(w.units) == w.count() && len(l.units) == l.count() && slices.Equal(w.units[:n], l.units[:n])
}

func (s *side) add(dir string, m Manifest, n Native, snap Snapshot, ack run.Observation, limit int, write bool) error {
	if !current(*s, ack, snap.Native, limit) {
		return refused
	}
	if s.count() == limit {
		if snap != s.last() {
			return refused
		}
		return nil
	}
	base := join(dir, n.OS)
	if n.OS == "linux" {
		peer := join(dir, "peer")
		if transfer(peer, n.Revision, snap) != nil {
			return refused
		}
		s.archive = join(peer, "out/run.tar")
		if write && os.Mkdir(base, 0700) != nil {
			return refused
		}
	} else {
		s.archive = join(base, "run.tar")
		var got Snapshot
		if load(join(base, "receipt"), &got) != nil || got != snap {
			return refused
		}
	}
	if !bridge.PrivateChild(base, true) {
		return refused
	}
	s.history = append(s.history, snap)
	s.manifest, s.stream = join(base, "manifest.json"), join(base, "stream.jsonl")
	h := sha256.New()
	var dst io.Writer = h
	var f *os.File
	if write {
		var err error
		f, err = os.OpenFile(s.stream, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		dst = io.MultiWriter(h, f)
	}
	s.units = nil
	manifest, err := inspectUnits(m, n, s.history, s.archive, dst, &s.units)
	if f != nil {
		if f.Sync() != nil {
			err = refused
		}
		if f.Close() != nil {
			return refused
		}
	}
	if err != nil {
		return err
	}
	if !bridge.PrivateChild(s.stream, false) || bridge.ArchiveHash(s.stream) != fmt.Sprintf("%x", h.Sum(nil)) {
		return refused
	}
	if len(manifest) == 0 {
		if !bridge.Absent(s.manifest) {
			return refused
		}
		return nil
	}
	if write && bridge.WriteNew(s.manifest, manifest) != nil {
		return refused
	}
	if !bridge.PrivateChild(s.manifest, false) || bridge.ArchiveHash(s.manifest) != bridge.Sum(manifest) {
		return refused
	}
	return nil
}

func (c *controller) report(out io.Writer) error {
	for _, x := range []struct {
		n Native
		s side
	}{{c.m.Windows, c.w}, {c.m.Linux, c.l}} {
		fmt.Fprintf(out, "%s/%s binary=%s worker=%s count=%d archive=%s sha256=%s\n", x.n.OS, x.n.Arch, x.n.Binary, x.n.Worker, x.s.count(), x.s.archive, x.s.last().Archive)
	}
	fmt.Fprintln(out, "receipt", c.parent)
	// A stop can race the last unit. Only a native done seal on both
	// sides permits comparison, even if both counts reached the bound.
	if c.w.last().Native.State.Status != run.Done || c.l.last().Native.State.Status != run.Done ||
		min(c.w.count(), c.l.count()) < len(c.m.Plan.Seeds) {
		fmt.Fprintln(out, "stopped or held, no final comparison")
		return nil
	}
	raw, err := c.m.tracePlan()
	if err != nil {
		return err
	}
	var inputs [5]io.Reader
	inputs[0] = bytes.NewReader(raw)
	for i, path := range []string{c.w.manifest, c.w.stream, c.l.manifest, c.l.stream} {
		f, e := os.Open(path)
		if e != nil {
			return refused
		}
		defer f.Close()
		inputs[i+1] = f
	}
	msg, err := stream.Compare("smoke", inputs, c.m.Scope)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "reference", msg)
	return nil
}
