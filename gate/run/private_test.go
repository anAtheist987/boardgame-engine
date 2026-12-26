package run

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPrivateHandle(t *testing.T) {
	dir := root(t)
	must(t, makeRoot(dir))
	path := join(dir, "pulse")
	must(t, save(path, "first"))
	f, err := openPrivate(path, readPrivate)
	must(t, err)
	defer f.Close()
	// Replacing the name must not change the object just validated.
	must(t, save(path, "second"))
	raw, err := io.ReadAll(f)
	must(t, err)
	if string(raw) != sum(encode("first"))+"\n"+string(encode("first")) {
		t.Fatal("reopened the replacement")
	}
	var s string
	must(t, load(path, &s))
	if s != "second" {
		t.Fatal("stale name")
	}
	link := join(dir, "link")
	must(t, os.Link(path, link))
	_, err = privateDigest(path)
	refused(t, err)
	refused(t, copyUnit(path, join(dir, "copy")))
	refused(t, load(path, &s))
	log, err := openPrivate(path, appendPrivate)
	if err == nil {
		log.Close()
		t.Fatal("opened aliased log")
	}
}

// A real status reader with a live identity. Never hand this directory
// to the process-killing cleanup fixture, since it names the test process.
func livePulse(t *testing.T) (*store, *heartbeat) {
	t.Helper()
	dir := join(t.TempDir(), "run")
	must(t, makeRoot(dir))
	must(t, create(dir, generation{1, "initial", "test"}, nil))
	s, err := open(dir)
	must(t, err)
	pid := os.Getpid()
	birth, err := process(pid)
	must(t, err)
	s.j.Status = Running
	s.j.Token = strings.Repeat("a", 32)
	s.j.Worker = identity{pid, birth}
	must(t, save(s.attempt("pid"), s.j.Worker))
	must(t, s.save())
	now := time.Now()
	h := &heartbeat{s.attempt("heartbeat"), now, beat{s.j.Token, 1, now.UTC()}}
	must(t, save(h.path, h.pulse))
	return s, h
}

func TestPulseReadGrace(t *testing.T) {
	s, h := livePulse(t)
	must(t, os.Remove(h.path))
	result := make(chan error, 1)
	go func() {
		time.Sleep(120 * time.Millisecond)
		result <- save(h.path, h.pulse)
	}()
	st, err := Status(s.root)
	must(t, <-result)
	must(t, err)
	if st.Status != Running || st.Counter != 1 || exists(s.path("FAILED")) {
		t.Fatal("transient miss latched", st)
	}
	must(t, os.Link(h.path, s.path("alias")))
	st, err = Status(s.root)
	must(t, err)
	if st.Status != Failed || !exists(s.path("FAILED")) {
		t.Fatal("alias escaped")
	}
}

func TestSlowPrivateOpen(t *testing.T) {
	dir := join(t.TempDir(), "private")
	must(t, makeRoot(dir))
	path := join(dir, "pulse")
	must(t, save(path, "ok"))
	attempts := 0
	f, err := retryOpen(path, readPrivate, time.Now().Add(ttl), func(p string, mode privateAccess) (*os.File, error) {
		attempts++
		switch attempts {
		case 1:
			time.Sleep(60 * time.Millisecond)
			return nil, replaced
		case 2:
			return nil, os.ErrNotExist
		}
		return openChecked(p, mode)
	})
	must(t, err)
	must(t, f.Close())
	if attempts != 3 {
		t.Fatal("missed reopen", attempts)
	}
	attempts = 0
	_, err = retryOpen(path, readPrivate, time.Now().Add(ttl), func(string, privateAccess) (*os.File, error) {
		attempts++
		return nil, invalid
	})
	if err != invalid || attempts != 1 {
		t.Fatal("retried a permanent refusal")
	}
}
