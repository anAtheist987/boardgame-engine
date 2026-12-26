// Package run supervises private, resumable, ordered command runs.
package run

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

type Input struct{ Path, SHA256 string }
type Unit struct {
	ID      string
	Argv    []string
	Env     []string
	Timeout time.Duration
}
type Plan struct {
	ID     string
	Inputs []Input
	Units  []Unit
}
type Options struct {
	Worker string // absolute path to the worker CLI, default os.Executable
}
type Seal struct {
	Plan, Chain string
	Count       int
}
type State struct {
	Status                     string
	Generation, Completed, PID int
	Counter                    uint64
	Wall                       time.Time
	Closed                     bool
}
type StopResult struct{ Acknowledged, Closed bool }

const (
	starting = "starting"
	Running  = "running"
	Stalled  = "stalled"
	Stopped  = "stopped"
	Done     = "done"
	Failed   = "failed"
	Unknown  = "unknown"
	ttl      = 20 * time.Second
)

var (
	invalid = errors.New("invalid run data")
	busy    = errors.New("run unavailable")
	failed  = errors.New("generation failed")
)

type manifest struct {
	Plan     Plan
	Worker   string
	Files    []Input // declared inputs, worker and commands with actual digests
	OS, Arch string
}
type identity struct {
	PID   int
	Birth string
}
type generation struct {
	Number       int
	Reason, Plan string
}
type journal struct {
	Reserved      time.Time
	Status, Token string
	Worker        identity
	Seal          Seal
}
type beat struct {
	Token   string
	Counter uint64
	Wall    time.Time
}
type terminal struct {
	Journal          journal
	Pulse            beat
	Log, Diagnostics string
	End              time.Time
}
type store struct {
	root, dir string
	gen       generation
	j         journal
	lease     *os.File // Linux worker and its guard share a generation lock.
}

func join(dir, name string) string { return filepath.Join(dir, name) }
func sum(b []byte) string          { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func encode(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
func digest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return digestFile(f)
}

func privateDigest(path string) (string, error) {
	f, err := openPrivate(path, readPrivate)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return digestFile(f)
}

func digestFile(f *os.File) (string, error) {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", invalid
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
func valid(s string) bool { return s != "" && utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

func pin(p Plan, worker string) (manifest, error) {
	m := manifest{Plan: p, Worker: worker, OS: runtime.GOOS, Arch: runtime.GOARCH}
	if !valid(p.ID) || len(p.Units) == 0 {
		return m, invalid
	}
	seen := map[string]string{}
	add := func(path, want string) error {
		if !valid(path) || !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return invalid
		}
		got, ok := seen[path]
		if !ok {
			var err error
			got, err = digest(path)
			if err != nil {
				return err
			}
			seen[path] = got
			m.Files = append(m.Files, Input{path, got})
		}
		if want != "" && got != want {
			return invalid
		}
		return nil
	}
	if err := add(worker, ""); err != nil {
		return m, err
	}
	for _, in := range p.Inputs {
		if err := add(in.Path, in.SHA256); err != nil {
			return m, err
		}
	}
	ids := map[string]bool{}
	for _, u := range p.Units {
		if !valid(u.ID) || ids[u.ID] || len(u.Argv) == 0 || u.Timeout <= 0 {
			return m, invalid
		}
		ids[u.ID] = true
		for _, a := range u.Argv {
			if !utf8.ValidString(a) || strings.ContainsRune(a, 0) {
				return m, invalid
			}
		}
		if err := add(u.Argv[0], ""); err != nil {
			return m, err
		}
		vars := map[string]bool{}
		for _, e := range u.Env {
			key, _, ok := strings.Cut(e, "=")
			key = strings.ToUpper(key)
			if !valid(e) || !ok || key == "" || vars[key] || strings.HasPrefix(key, "GATERUN_") {
				return m, invalid
			}
			vars[key] = true
		}
	}
	return m, nil
}

func publish(f *os.File, path string) error {
	err := f.Sync()
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	deadline := time.Now().Add(time.Second)
	for {
		err = replacePrivate(f.Name(), path)
		if err == nil {
			return syncDir(filepath.Dir(path))
		}
		if runtime.GOOS != "windows" || time.Now().After(deadline) {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}
func save(path string, v any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".part-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	raw := encode(v)
	if _, err = f.Write(append([]byte(sum(raw)+"\n"), raw...)); err != nil {
		f.Close()
		return err
	}
	return publish(f, path)
}
func load(path string, v any) error {
	return loadUntil(path, v, time.Now().Add(ttl))
}

// Polling a not-yet-created marker does not authorize a failure latch.
func loadUntil(path string, v any, deadline time.Time) error {
	raw, err := privateBytes(path, deadline)
	if err != nil {
		return err
	}
	hash, data, ok := bytes.Cut(raw, []byte("\n"))
	if !ok || string(hash) != sum(data) || json.Unmarshal(data, v) != nil || !bytes.Equal(data, encode(v)) {
		return invalid
	}
	return nil
}

// Unexpected access errors must never be interpreted as absence.
func exists(path string) bool { _, err := os.Lstat(path); return !os.IsNotExist(err) }

func (s *store) path(name string) string { return join(s.dir, name) }
func (s *store) unit(i int) string       { return s.path(fmt.Sprintf("%08d.unit", i)) }
func (s *store) save() error             { return save(s.path("state"), s.j) }
func (s *store) latch(reason string) error {
	if !exists(s.path("FAILED")) {
		if err := save(s.path("FAILED"), reason); err != nil {
			return err
		}
	}
	return failed
}
func (s *store) readPlan() (manifest, error) {
	var m manifest
	if err := load(join(s.root, "plan"), &m); err != nil || sum(encode(m)) != s.gen.Plan {
		return m, invalid
	}
	return m, nil
}
func (s *store) checkPlan() (manifest, error) {
	m, err := s.readPlan()
	if err != nil {
		return m, err
	}
	got, err := pin(m.Plan, m.Worker)
	if err != nil || sum(encode(got)) != s.gen.Plan {
		return m, invalid
	}
	return m, nil
}

func next(prev Seal, id, digest string) Seal {
	prev.Chain = sum(encode([]string{prev.Chain, id, digest}))
	prev.Count++
	return prev
}
func genesis(plan string) Seal { return Seal{Plan: plan, Chain: plan} }

// Rebuild the exact committed prefix. Never infer a commit from a file name.
func (s *store) verifyPrefix(m manifest) error {
	seal := genesis(s.gen.Plan)
	if s.j.Seal.Count < 0 || s.j.Seal.Count > len(m.Plan.Units) {
		return invalid
	}
	for i, u := range m.Plan.Units[:s.j.Seal.Count] {
		path := s.unit(i)
		hash, err := privateDigest(path)
		if err != nil {
			return err
		}
		seal = next(seal, u.ID, hash)
	}
	if seal != s.j.Seal {
		return invalid
	}
	return nil
}

func generationDir(root string, n int) string { return join(root, fmt.Sprintf("g%06d", n)) }
func open(root string) (*store, error) {
	s := &store{root: root}
	if err := load(join(root, "current"), &s.gen); err != nil || s.gen.Number < 1 {
		return nil, invalid
	}
	s.dir = generationDir(root, s.gen.Number)
	if err := private(s.dir, true); err != nil {
		return nil, err
	}
	var g generation
	if load(s.path("generation"), &g) != nil || g != s.gen || load(s.path("state"), &s.j) != nil {
		return nil, s.latch("metadata")
	}
	return s, nil
}

func create(root string, g generation, prev *store) error {
	dir := generationDir(root, g.Number)
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	s := store{root: root, dir: dir, gen: g, j: journal{Status: Unknown, Seal: genesis(g.Plan)}}
	if err := save(s.path("generation"), g); err != nil {
		return err
	}
	if prev != nil {
		for i := 0; i < prev.j.Seal.Count; i++ {
			if err := copyUnit(prev.unit(i), s.unit(i)); err != nil {
				return err
			}
		}
		s.j.Seal = prev.j.Seal
	}
	if err := s.save(); err != nil {
		return err
	}
	return save(join(root, "current"), g)
}
func copyUnit(src, dst string) error {
	in, err := openPrivate(src, readPrivate)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.CreateTemp(filepath.Dir(dst), ".part-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = io.Copy(f, in); err != nil {
		f.Close()
		return err
	}
	return publish(f, dst)
}

func lock(root string) (func(), error) {
	return lockUntil(root, time.Now().Add(30*time.Second))
}

func lockUntil(root string, deadline time.Time) (func(), error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return nil, invalid
	}
	for p := root; p != filepath.Dir(p); p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if err != nil || !st.IsDir() {
			return nil, invalid
		}
	}
	if err := privateRoot(root); err != nil {
		return nil, err
	}
	for {
		release, err := tryLock(root)
		if !errors.Is(err, busy) || time.Now().After(deadline) {
			return release, err
		}
		time.Sleep(15 * time.Millisecond)
	}
}
