//go:build bge_test

package host

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"bge.invalid/engine/unstable/storage"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

const twinBox = ".wr-twin-v1"

// TestOrdinaryStore protects both driver modes, including a renamed root.
// Twin journals also live outside the ordinary match-* namespace.
func TestOrdinaryStore(dir string) bool {
	if strings.HasPrefix(strings.ToLower(filepath.Base(dir)), twinRoot) {
		return false
	}
	_, err := os.Lstat(filepath.Join(dir, twinBox))
	return os.IsNotExist(err)
}

// TestOpen opens one isolated, one-request server. A nil request means
// a private control. Only the trusted tagged composition supplies factory,
// which receives nil for the unmarked branch.
func (t *TestTwin) TestOpen(ctx context.Context, match string, req *wire.Request, seed *[32]byte,
	factory func(*TestMarkerContext) (exec.Factory, error)) (*Server, error) {
	if t == nil || t.pin == "" || t.context.Match != match || factory == nil ||
		req != nil && (req.Match != match || req.Cmd == "table") {
		return nil, ErrStore
	}
	create := req != nil && req.Cmd == "new"
	if create && (seed == nil || *seed != t.seed || !t.matches(1, *req)) {
		return nil, ErrStore
	}
	// Windows may supply a short-name TEMP. Check every component for
	// indirection and commit to the exact caller spelling for all reopens.
	for parent := filepath.Dir(t.dir); ; parent = filepath.Dir(parent) {
		if info, err := os.Lstat(parent); err != nil || !info.IsDir() {
			return nil, ErrStore
		}
		if filepath.Dir(parent) == parent {
			break
		}
	}
	if !safeTwinRoot(t.dir, create) {
		return nil, ErrStore
	}

	s, err := Open(ctx, t.dir)
	if err != nil {
		return nil, ErrStore
	}
	ready := false
	defer func() {
		if !ready {
			s.Close()
		}
	}()

	// Never install on an existing ordinary server. Verify or reserve
	// the namespace under serve.lock before asking for any game factory.
	path, fresh, err := t.history(create)
	if err != nil {
		return nil, ErrStore
	}
	var marker *TestMarkerContext
	if t.role != "control" {
		c := t.context
		marker = &c
	}
	f, err := factory(marker)
	if err != nil || f.Versions.Game != "WR" || s.Register(f) != nil {
		return nil, ErrStore
	}
	s.TestSetup(&t.seed, "")
	m := s.slot(match)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dir, m.hooks.twin = path, t
	if !fresh && !m.completeJournal() || m.recover() != "" || !fresh && m.engine == nil {
		return nil, ErrStore
	}
	if req != nil && req.IsWrite() && !m.twinWrite(*req) {
		return nil, ErrStore
	}
	ready = true
	return s, nil
}

func safeTwinRoot(dir string, create bool) bool {
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return create
	}
	if err != nil || !info.IsDir() {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return err == nil && create
	}
	for _, e := range entries {
		if !(e.Name() == "serve.lock" && e.Type().IsRegular() || e.Name() == twinBox && e.IsDir()) {
			return false
		}
	}
	return true
}

// The only child name commits to the whole independent descriptor, absolute
// store identity and role. A missing or partial installation cannot fall
// back to a different plan. No domain or token is written as metadata.
func (t *TestTwin) history(create bool) (string, bool, error) {
	if !safeTwinRoot(t.dir, create) {
		return "", false, ErrStore
	}
	h, err := wire.Digest([]string{t.pin, t.dir, t.role})
	if err != nil {
		return "", false, ErrStore
	}
	box := filepath.Join(t.dir, twinBox)
	name := strings.TrimPrefix(h, "sha256:")
	path := filepath.Join(box, name)
	entries, err := os.ReadDir(box)
	if os.IsNotExist(err) && create {
		if os.Mkdir(box, 0700) != nil || os.Mkdir(path, 0700) != nil {
			return "", false, ErrStore
		}
		return path, true, nil
	}
	if err != nil || len(entries) != 1 || entries[0].Name() != name || !entries[0].IsDir() {
		return "", false, ErrStore
	}
	files, err := os.ReadDir(path)
	if err != nil {
		return "", false, ErrStore
	}
	for _, e := range files {
		if !e.Type().IsRegular() && !e.IsDir() {
			return "", false, ErrStore
		}
	}
	return path, false, nil
}

func (m *match) twinWrite(req wire.Request) bool {
	// Let exact retries use the normal durable receipt path at any depth.
	_, retry, err := m.log.Lookup(req)
	if err != nil || retry {
		return retry && err == nil
	}
	t := m.hooks.twin
	if m.hooks.through < int64(len(t.writes)) {
		return t.matches(m.hooks.through+1, req)
	}
	return req.Cmd != "new" && (t.role != "sample" || m.hooks.anchor != nil)
}

// Verify the source prefix during reduction, before even opening genesis.
// The sampled branch may cross the anchor only through the sampler.
func (m *match) twinRecovery(r storage.Recovery, a *cloneAnchor) (storage.Recovery, error) {
	t := m.hooks.twin
	if a != nil && !t.sampleAt(a.Observer, a.Seed, a.Seq) || !m.sampleSeal(a, false) {
		return storage.Recovery{}, ErrStore
	}
	r.Restore = nil
	replay := r.Replay
	r.Replay = func(rec storage.Record) error {
		if rec.Step == nil || rec.Step.Seq != m.hooks.through+1 ||
			rec.Genesis != nil && rec.Genesis.Seed != t.seed {
			return ErrStore
		}
		seq := rec.Step.Seq
		if seq <= int64(len(t.writes)) {
			if !t.matches(seq, rec.Request) {
				return ErrStore
			}
		} else if t.role == "sample" && a == nil {
			return ErrStore
		}
		if err := replay(rec); err != nil {
			return err
		}
		m.hooks.through = seq
		return nil
	}
	return r, nil
}

// A second commitment beside the sample directory distinguishes removal
// of the entire anchor (even before any suffix) from a never-sampled twin.
// A torn pair is unusable and must be discarded by the operator.
func (m *match) sampleSeal(a *cloneAnchor, install bool) bool {
	seal := filepath.Join(m.dir, ".wr-sampled")
	if a == nil {
		_, err := os.Lstat(seal)
		return os.IsNotExist(err)
	}
	h, err := wire.Digest(struct {
		Pin    string
		Anchor cloneAnchor
	}{m.hooks.twin.pin, *a})
	if err != nil {
		return false
	}
	if install {
		f, err := os.OpenFile(seal, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return false
		}
		_, err = f.WriteString(h)
		if err == nil {
			err = f.Sync()
		}
		return f.Close() == nil && err == nil
	}
	info, err := os.Lstat(seal)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(h)) {
		return false
	}
	raw, err := os.ReadFile(seal)
	return err == nil && string(raw) == h
}
