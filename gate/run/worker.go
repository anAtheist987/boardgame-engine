package run

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// Command applies the platform's invisible child settings. Units spawning
// children must apply these settings at every level.
func Command(ctx context.Context, exe string, args ...string) *exec.Cmd {
	return command(ctx, append([]string{exe}, args...))
}
func environment(s *store, u Unit) []string {
	env := []string{"GOMAXPROCS=4", "GOPROXY=off", "GOTOOLCHAIN=local", "GATERUN_STOP=" + s.attempt("stop")}
	return append(env, u.Env...)
}

type heartbeat struct {
	path  string
	last  time.Time
	pulse beat
}

func (h *heartbeat) timely(now time.Time) bool {
	elapsed := now.Sub(h.last)
	wall := now.UTC().Sub(h.pulse.Wall)
	return elapsed >= 0 && elapsed <= ttl && wall >= 0 && wall <= ttl
}

func (h *heartbeat) tick(now time.Time) error {
	var prev beat
	if loadUntil(h.path, &prev, h.last.Add(ttl)) != nil || prev != h.pulse || !h.timely(now) {
		return invalid
	}
	h.pulse.Counter++
	h.pulse.Wall = now.UTC()
	h.last = now
	return save(h.path, h.pulse)
}
func (h *heartbeat) run(stop <-chan struct{}, result chan<- error, cancel context.CancelFunc) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if err := h.tick(time.Now()); err != nil {
				cancel()
				result <- err
				return
			}
		case <-stop:
			result <- h.tick(time.Now())
			return
		}
	}
}

// Work is the detached worker entry point. Exit the process immediately
// when it returns so that all process containment handles are released.
func Work(ctx context.Context, dir, token string) error {
	return work(ctx, dir, token, nil)
}

// WorkWindow accepts only the reserved start and stops at the exclusive bound.
// Use the same token-bound request and acknowledgement as a manual stop.
func WorkWindow(ctx context.Context, dir, token string, from, limit int) error {
	return work(ctx, dir, token, &Window{From: from, Limit: limit})
}

func work(ctx context.Context, dir, token string, w *Window) (err error) {
	release, err := lock(dir)
	if err != nil {
		return err
	}
	s, err := open(dir)
	if err != nil || !validToken(token) || s.j.Token != token || s.j.Status != starting || time.Since(s.j.Reserved) > 30*time.Second || exists(s.path("FAILED")) {
		release()
		return invalid
	}
	phase := "worker startup"
	defer func() {
		if err != nil {
			s.latch(phase)
		}
	}()
	log, err := openPrivate(s.attempt("log"), appendPrivate)
	if err != nil {
		release()
		return err
	}
	defer log.Close()
	if err = s.contain(log); err != nil {
		release()
		return err
	}
	if s.lease != nil {
		defer s.lease.Close()
	}
	diag, err := openPrivate(s.attempt("stderr"), appendPrivate)
	if err != nil {
		release()
		return err
	}
	defer diag.Close()
	os.Stdout, os.Stderr = log, diag
	h := heartbeat{path: s.attempt("heartbeat"), last: time.Now()}
	birth, err := process(os.Getpid())
	s.j.Worker = identity{os.Getpid(), birth}
	s.j.Status = Running
	h.pulse = beat{token, 1, h.last.UTC()}
	if err != nil || !validIdentity(s.j.Worker) || save(s.attempt("pid"), s.j.Worker) != nil || s.save() != nil || save(h.path, h.pulse) != nil {
		release()
		return invalid
	}
	// Startup syncs can consume a full pulse interval before the ticker
	// exists. Do not start a unit that the first tick must invalidate.
	if !h.timely(time.Now()) {
		phase = "worker startup heartbeat"
		release()
		return invalid
	}
	release()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := make(chan struct{})
	result := make(chan error, 1)
	go h.run(stop, result, cancel)
	defer func() {
		if stop != nil {
			close(stop)
			if <-result != nil {
				phase = "worker heartbeat"
			}
		}
	}()
	phase = "worker prefix"
	m, err := s.checkPlan()
	if err != nil || s.verifyPrefix(m) != nil {
		return invalid
	}
	limit := len(m.Plan.Units)
	if w != nil {
		if s.gen.Number != 1 || w.From != s.j.Seal.Count || w.Limit <= w.From || w.Limit > limit {
			return invalid
		}
		limit = w.Limit
	}
	phase = "worker unit"
	for s.j.Seal.Count < limit {
		if exists(s.attempt("stop")) {
			break
		}
		if ctx.Err() != nil || exists(s.path("FAILED")) {
			return failed
		}
		if err = s.executeUnit(ctx, m, log, diag); err != nil {
			return err
		}
	}
	// The pulse covers final re-hashing and log sync too.
	phase = "worker final verification"
	if _, err = s.checkPlan(); err != nil || s.verifyPrefix(m) != nil {
		return invalid
	}
	if log.Sync() != nil || diag.Sync() != nil {
		return failed
	}
	phase = "worker terminal"
	release, err = lock(dir)
	if err != nil {
		return err
	}
	defer release()
	if err = s.checkOwner(); err != nil {
		return err
	}
	if limit < len(m.Plan.Units) && s.j.Seal.Count == limit && !exists(s.attempt("stop")) {
		if err = save(s.attempt("stop"), token); err != nil {
			return err
		}
	}
	if exists(s.attempt("stop")) {
		s.j.Status = Stopped
		if err = save(s.attempt("ack"), token); err != nil {
			return err
		}
	} else if s.j.Seal.Count == len(m.Plan.Units) {
		s.j.Status = Done
	} else {
		return failed
	}
	t, err := s.terminal(beat{})
	if err != nil {
		return err
	}
	close(stop)
	stop = nil
	phase = "worker heartbeat"
	if err = <-result; err != nil || ctx.Err() != nil {
		return failed
	}
	t.Pulse = h.pulse
	t.End = time.Now().UTC()
	if t.End.Before(h.pulse.Wall) || t.End.Sub(h.pulse.Wall) > ttl {
		return invalid
	}
	phase = "worker terminal publication"
	if err = save(s.attempt("done"), t); err != nil {
		return err
	}
	return s.save()
}

func (s *store) checkOwner() error {
	current, err := open(s.root)
	if err != nil || current.gen != s.gen || current.j != s.j || exists(s.path("FAILED")) {
		return invalid
	}
	if alive, err := s.live(); err != nil || !alive {
		return invalid
	}
	return nil
}

func (s *store) executeUnit(ctx context.Context, m manifest, log, diag *os.File) error {
	i := s.j.Seal.Count
	u := m.Plan.Units[i]
	f, err := os.CreateTemp(s.dir, ".part-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	started := time.Now()
	unitCtx, cancel := context.WithTimeout(ctx, u.Timeout)
	defer cancel()
	err = execute(unitCtx, s, u, f, diag)
	if err != nil || unitCtx.Err() != nil {
		return failed
	}
	if _, err = fmt.Fprintf(log, "unit=%d ms=%d\n", i, time.Since(started).Milliseconds()); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if _, err := f.Seek(0, 0); err != nil {
		return err
	}
	hash, err := digestFile(f)
	if err != nil {
		return err
	}
	release, err := lock(s.root)
	if err != nil {
		return err
	}
	defer release()
	if err = s.checkOwner(); err != nil {
		return err
	}
	if exists(s.unit(i)) {
		return invalid
	}
	if err = publish(f, s.unit(i)); err != nil {
		return err
	}
	s.j.Seal = next(s.j.Seal, u.ID, hash)
	return s.save()
}
