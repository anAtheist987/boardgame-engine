package run

import (
	"errors"
	"io"
	"os"
	"time"
)

type privateAccess int

const (
	readPrivate privateAccess = iota
	appendPrivate
	privateDir
	runRoot
)

// A replacement can unlink the old object between opening it and asking
// for its link count. Never consume that object, and never relax the
// single-link check. Reopen the name to validate its current generation.
var replaced = errors.New("private file replaced")

func transient(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, replaced)
}

// Every required file has the same liveness budget, including direct
// readers of a pulse, generation or seal. A missing directory cannot be
// a file replacement. Non-latching polls may use no budget.
func openPrivate(path string, mode privateAccess) (*os.File, error) {
	return retryOpen(path, mode, time.Now().Add(ttl), openChecked)
}

func retryOpen(path string, mode privateAccess, deadline time.Time, open func(string, privateAccess) (*os.File, error)) (*os.File, error) {
	for delay := time.Millisecond; ; delay = min(delay*2, 25*time.Millisecond) {
		f, err := open(path, mode)
		if !transient(err) || mode == privateDir || mode == runRoot {
			return f, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, err
		}
		time.Sleep(min(left, delay))
	}
}

func checkPrivate(path string, mode privateAccess) error {
	f, err := openPrivate(path, mode)
	if err != nil {
		return err
	}
	return f.Close()
}

func privateRoot(path string) error { return checkPrivate(path, runRoot) }

func private(path string, dir bool) error {
	if dir {
		return checkPrivate(path, privateDir)
	}
	return checkPrivate(path, readPrivate)
}

func privateBytes(path string, deadline time.Time) ([]byte, error) {
	f, err := retryOpen(path, readPrivate, deadline, openChecked)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}
