package run

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *store) attempt(name string) string { return s.path(s.j.Token + "." + name) }

func validToken(token string) bool {
	return len(token) == 32 && strings.Trim(token, "0123456789abcdef") == ""
}

func (s *store) live() (bool, error) {
	if !validIdentity(s.j.Worker) || !validToken(s.j.Token) {
		return false, invalid
	}
	var id identity
	if err := load(s.attempt("pid"), &id); err != nil || id != s.j.Worker {
		return false, invalid
	}
	birth, err := process(id.PID)
	return birth == id.Birth, err
}
func (s *store) closed() (bool, error) {
	if s.j.Status == starting {
		if time.Since(s.j.Reserved) <= 30*time.Second {
			return false, nil
		}
		return treeClosed(s)
	}
	if s.j.Status == Unknown && s.j.Worker == (identity{}) {
		return treeClosed(s)
	}
	alive, err := s.live()
	if err != nil || alive {
		return false, err
	}
	return treeClosed(s)
}

func (s *store) terminal(p beat) (terminal, error) {
	t := terminal{Journal: s.j, Pulse: p}
	for name, dst := range map[string]*string{"log": &t.Log, "stderr": &t.Diagnostics} {
		path := s.attempt(name)
		var err error
		if *dst, err = privateDigest(path); err != nil {
			return t, err
		}
	}
	for _, name := range []string{"stop", "ack"} {
		path := s.attempt(name)
		if s.j.Status == Stopped {
			var token string
			if load(path, &token) != nil || token != s.j.Token {
				return t, invalid
			}
		} else if exists(path) {
			return t, invalid
		}
	}
	return t, nil
}

func (s *store) inspect() (State, error) {
	st := State{Status: Unknown, Generation: s.gen.Number, Completed: s.j.Seal.Count, PID: s.j.Worker.PID}
	reject := func(why string) (State, error) {
		st.Status = Failed
		err := s.latch(why)
		if err == failed {
			err = nil
		}
		return st, err
	}
	closed, err := s.closed()
	if err != nil {
		return reject("identity")
	}
	st.Closed = closed
	if exists(s.path("FAILED")) {
		st.Status = Failed
		return st, nil
	}
	if s.j.Status == Unknown {
		return st, nil
	}
	if s.j.Status == starting {
		if closed {
			return reject("worker startup expired")
		}
		return st, nil
	}
	var p beat
	if load(s.attempt("heartbeat"), &p) != nil || p.Token != s.j.Token || p.Wall.IsZero() {
		return reject("heartbeat")
	}
	st.Counter, st.Wall = p.Counter, p.Wall
	if !closed {
		alive, err := s.live()
		if err != nil || (!alive && s.j.Status == Running) {
			return reject("worker lost")
		}
		st.Status = Running
		if age := time.Since(p.Wall); age < 0 || age > ttl {
			st.Status = Stalled
		}
		return st, nil
	}
	if s.j.Status != Stopped && s.j.Status != Done {
		return reject("worker lost")
	}
	m, err := s.checkPlan()
	if err != nil || s.verifyPrefix(m) != nil || s.j.Status == Done && st.Completed != len(m.Plan.Units) {
		return reject("evidence")
	}
	var got terminal
	want, err := s.terminal(p)
	if err != nil || load(s.attempt("done"), &got) != nil {
		return reject("terminal")
	}
	want.End = got.End
	if got != want || p.Counter == 0 || got.End.Before(p.Wall) || got.End.Sub(p.Wall) > ttl {
		return reject("terminal binding")
	}
	st.Status = s.j.Status
	return st, nil
}

// Status reconciles process loss and invalid terminal data into a durable failure.
func Status(dir string) (State, error) {
	return attemptStatus(dir, "")
}

func attemptStatus(dir, token string) (State, error) {
	st := State{Status: Unknown}
	release, err := lock(dir)
	if err != nil {
		return st, err
	}
	defer release()
	s, err := open(dir)
	if err != nil {
		if errors.Is(err, failed) {
			return State{Status: Failed}, nil
		}
		return st, err
	}
	if token != "" && token != s.j.Token {
		return st, invalid
	}
	return s.inspect()
}

func Verify(dir string) (Seal, error) {
	release, err := lock(dir)
	if err != nil {
		return Seal{}, err
	}
	defer release()
	s, err := open(dir)
	if err != nil {
		return Seal{}, err
	}
	st, err := s.inspect()
	if err != nil {
		return Seal{}, err
	}
	if st.Status != Done || !st.Closed {
		return Seal{}, busy
	}
	return s.j.Seal, nil
}

// Start also resumes a stopped run. The worker must implement the CLI's
// work and (on Linux) guard entry points.
func Start(dir string, p Plan, opt Options) error {
	return launch(dir, p, opt, nil)
}

// Window is checked under the runner lock before dispatch. Previous must
// identify the last closed, stopped attempt or be empty for a new run.
type Window struct {
	From, Limit int
	Previous    string
}

// StartWindow keeps the complete pinned plan and limits this invocation.
// The worker must implement the work-window entry point.
func StartWindow(dir string, p Plan, opt Options, w Window) error {
	if w.From < 0 || w.From >= w.Limit || w.Limit > len(p.Units) || w.Previous == "" && w.From != 0 {
		return invalid
	}
	return launch(dir, p, opt, &w)
}

func launch(dir string, p Plan, opt Options, w *Window) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return invalid
	}
	worker := opt.Worker
	if worker == "" {
		var err error
		worker, err = os.Executable()
		if err != nil {
			return err
		}
	}
	if !exists(dir) {
		if err := makeRoot(dir); err != nil && !os.IsExist(err) {
			return err
		}
	}
	release, err := lock(dir)
	if err != nil {
		return err
	}
	token, err := reserve(dir, p, worker, w)
	release()
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		ready, err := workerReady(dir, token)
		if err != nil {
			return err
		}
		if ready {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	return errors.New("worker readiness timeout")
}

// Use one locked observation. A heartbeat name can become visible during
// startup before its directory sync completes, or belong to a prior attempt.
func workerReady(dir, token string) (bool, error) {
	st, err := attemptStatus(dir, token)
	if err != nil {
		return false, err
	}
	if st.Status == Failed {
		return false, failed
	}
	return st.Counter > 0 && (st.Status == Running || st.Status == Stopped || st.Status == Done), nil
}

func start(dir string, p Plan, worker string) (string, error) {
	return reserve(dir, p, worker, nil)
}
func reserve(dir string, p Plan, worker string, w *Window) (string, error) {
	if w != nil && (w.Previous == "") == exists(join(dir, "current")) {
		return "", invalid
	}
	m, err := pin(p, worker)
	if !exists(join(dir, "current")) {
		if err != nil {
			return "", err
		}
		entries, e := os.ReadDir(dir)
		if e != nil {
			return "", e
		}
		for _, f := range entries {
			if f.Name() != "lock" {
				return "", invalid
			}
		}
		if e = save(join(dir, "plan"), m); e != nil {
			return "", e
		}
		if e = create(dir, generation{1, "initial", sum(encode(m))}, nil); e != nil {
			return "", e
		}
	}
	s, e := open(dir)
	if e != nil {
		return "", e
	}
	if err != nil || sum(encode(m)) != s.gen.Plan {
		return "", s.latch("plan mismatch")
	}
	if _, err = s.readPlan(); err != nil {
		return "", s.latch("plan changed")
	}
	st, err := s.inspect()
	if err != nil {
		return "", err
	}
	if !st.Closed || st.Status != Unknown && st.Status != Stopped {
		return "", busy
	}
	if w != nil && (s.gen.Number != 1 || s.j.Token != w.Previous || st.Completed != w.From || w.Previous != "" && st.Status != Stopped) {
		return "", invalid
	}
	if s.verifyPrefix(m) != nil {
		return "", s.latch("prefix")
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return "", err
	}
	token := fmt.Sprintf("%x", nonce)
	s.j.Token = token
	s.j.Status = starting
	s.j.Reserved = time.Now().UTC()
	s.j.Worker = identity{}
	for _, name := range []string{"log", "stderr"} {
		f, err := os.OpenFile(s.attempt(name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return "", err
		}
		if err = f.Close(); err != nil {
			return "", err
		}
	}
	// Persist the claim before dispatch. Even if the submitter dies inside
	// dispatch, the worker can bind its own PID once the kernel drops the lock.
	if s.save() != nil {
		return "", s.latch("reservation")
	}
	argv := []string{worker, "work", dir, token}
	if w != nil {
		argv = []string{worker, "work-window", dir, token, fmt.Sprint(w.From), fmt.Sprint(w.Limit)}
	}
	if _, err := dispatch(argv); err != nil {
		return "", s.latch("dispatch")
	}
	return token, nil
}

var errStopTimeout = errors.New("stop timeout")

// Stop requests a boundary and waits up to wait for both acknowledgement
// and closure. Expiry never implicitly escalates to Kill.
func Stop(dir string, wait time.Duration) (StopResult, error) {
	deadline := time.Now().Add(wait)
	var result StopResult
	release, err := lockUntil(dir, deadline)
	if err != nil {
		return result, err
	}
	s, err := open(dir)
	if err == nil && s.j.Status != Running {
		err = busy
	}
	if err == nil {
		var alive bool
		alive, err = s.controllable()
		if err != nil {
			err = s.latch("identity")
		} else if !alive {
			err = s.latch("worker lost")
		} else if exists(s.path("FAILED")) {
			err = busy
		} else if !exists(s.attempt("stop")) {
			err = save(s.attempt("stop"), s.j.Token)
		}
	}
	release()
	if err != nil {
		return result, err
	}
	for {
		result.Closed, err = s.closed()
		var ack string
		result.Acknowledged = loadUntil(s.attempt("ack"), &ack, time.Time{}) == nil && ack == s.j.Token
		if err != nil {
			return result, err
		}
		if result.Closed {
			st, err := Status(dir)
			if err != nil {
				return result, err
			}
			if !result.Acknowledged || st.Status != Stopped || st.PID != s.j.Worker.PID {
				return result, failed
			}
			return result, nil
		}
		if time.Now().After(deadline) {
			return result, errStopTimeout
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// Kill requests forced failure. A nil error acknowledges the request only.
// On Linux the worker observes the latch and closes its guard pipe. A
// suspended worker can leave the request pending indefinitely. Retain the
// reservation until Status reports Failed with Closed true.
func Kill(dir string) error {
	release, err := lock(dir)
	if err != nil {
		return err
	}
	defer release()
	s, err := open(dir)
	if err != nil {
		return err
	}
	if s.j.Status != Running {
		return busy
	}
	alive, err := s.controllable()
	if err != nil || !alive {
		return s.latch("identity")
	}
	return s.forceWorker()
}

// Clear archives a failed generation. Copy only a fully verified prefix.
// A damaged prefix forces a fresh generation from index zero.
func Clear(dir, reason string) (int, error) {
	if strings.TrimSpace(reason) == "" || !utf8.ValidString(reason) {
		return 0, invalid
	}
	release, err := lock(dir)
	if err != nil {
		return 0, err
	}
	defer release()
	s, err := open(dir)
	if err != nil {
		return 0, err
	}
	st, err := s.inspect()
	if err != nil || st.Status != Failed || !st.Closed {
		return 0, busy
	}
	m, err := s.checkPlan()
	if err != nil {
		return 0, err
	}
	prev := s
	if s.verifyPrefix(m) != nil {
		prev = nil
	}
	n := s.gen.Number + 1
	if err = create(dir, generation{n, reason, s.gen.Plan}, prev); err != nil {
		return 0, err
	}
	return n, nil
}
