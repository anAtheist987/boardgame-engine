package storage

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func TestCreationOnlyClose(t *testing.T) {
	for _, next := range []string{"commit", "reject", "explicit"} {
		t.Run(next, func(t *testing.T) {
			dir := t.TempDir()
			create, commit, reject, _ := fixture(t)
			s := openTest(t, dir, hooks())
			appendTest(t, s, create)
			for range 2 {
				if s.SaveHead(1, func() ([]byte, error) {
					t.Fatal("snapshot of creation alone")
					return nil, nil
				}) != nil {
					t.Fatal("close save")
				}
				closeTest(t, s)
				for _, name := range []string{"checkpoint.json", prefixFile} {
					if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
						t.Fatal("unexpected cache", name)
					}
				}
				s = openTest(t, dir, hooks())
				if !s.marked {
					t.Fatal("creation lost clean marker")
				}
				checkRetry(t, s, create)
			}
			switch next {
			case "commit":
				appendTest(t, s, commit)
			case "reject":
				appendTest(t, s, reject)
			case "explicit":
				checkpointTest(t, s, "explicit")
			}
			if err := s.SaveHead(s.seq, func() ([]byte, error) {
				if next == "explicit" {
					t.Fatal("rewrote explicit head")
				}
				return []byte(next), nil
			}); err != nil {
				t.Fatal(err)
			}
			closeTest(t, s)
			h := hooks()
			h.Replay = func(Record) error { t.Fatal("unexpected replay"); return nil }
			h.Restore = func(_, _ Record, payload []byte) error {
				if string(payload) != next {
					t.Fatal("wrong checkpoint")
				}
				return nil
			}
			s = openTest(t, dir, h)
			if s.savedEnd != s.head.end || !bytes.Equal(s.prefix, readFile(t, dir, prefixFile)) {
				t.Fatal("missing head pair")
			}
			if next == "reject" {
				checkRetry(t, s, reject)
			}
		})
	}
}

func TestHeadTail(t *testing.T) {
	for n := 0; n <= 33; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dir := t.TempDir()
			a, _, reject, _ := fixture(t)
			s := openTest(t, dir, hooks())
			appendTest(t, s, a)
			checkpointTest(t, s, "one")
			for i := int64(0); i < int64(n); i++ {
				_, r, _, _ := fixture(t)
				id := fmt.Sprintf("advance_%016d", i)
				r.Request.CommandID = id
				r.Result.Receipt.CommandID = id
				r.Step.Seq = 2 + i
				r.Result.Rev = 2 + i
				r.Result.Receipt.Rev = 2 + i
				r.Result.Receipt.Events = [2]int64{2 + 2*i, 3 + 2*i}
				for k := range r.Result.Data.(wire.WriteData).Events {
					e := &r.Result.Data.(wire.WriteData).Events[k]
					e.EventID = 2 + 2*i + int64(k)
					e.Rev = 2 + i
				}
				appendTest(t, s, r)
			}
			seq := int64(n + 1)
			called := 0
			snap := func() ([]byte, error) { called++; return []byte("head"), nil }
			if s.SaveHead(seq+1, snap) != ErrInvalid || s.SaveHead(seq, snap) != nil || s.SaveHead(seq, snap) != nil || called != min(1, n) {
				t.Fatal("wrong save cadence")
			}
			closeTest(t, s)
			verify := func(rejected bool) *Store {
				h := hooks()
				restores := 0
				h.Restore = func(_, at Record, p []byte) error {
					restores++
					want := "head"
					if n == 0 && !rejected {
						want = "one"
					}
					if at.Step.Seq != seq || string(p) != want {
						t.Fatal("wrong snapshot")
					}
					return nil
				}
				h.Replay = func(Record) error { t.Fatal("nonempty tail"); return nil }
				x := openTest(t, dir, h)
				if !x.marked || restores != 1 || x.savedEnd != x.head.end || !bytes.Equal(x.prefix, readFile(t, dir, prefixFile)) {
					t.Fatal("head did not cover log")
				}
				if x.SaveHead(seq, func() ([]byte, error) { t.Fatal("rewrote current head"); return nil, nil }) != nil {
					t.Fatal("resave")
				}
				return x
			}
			s = verify(false)
			appendTest(t, s, reject)
			if s.SaveHead(seq, snap) != nil || called != min(1, n)+1 {
				t.Fatal("missed trailing reject")
			}
			closeTest(t, s)
			s = verify(true)
			checkRetry(t, s, reject)
		})
	}
}

func TestHeadDamage(t *testing.T) {
	dir := t.TempDir()
	a, b, c, _ := fixture(t)
	s := openTest(t, dir, hooks())
	appendTest(t, s, a, b, c)
	if s.SaveHead(2, func() ([]byte, error) { return []byte("payload"), nil }) != nil {
		t.Fatal("save")
	}
	closeTest(t, s)
	cp := readFile(t, dir, "checkpoint.json")
	corrupt := bytes.Clone(cp)
	corrupt[bytes.Index(cp, []byte(payloadStart))+len(payloadStart)] ^= 1
	for _, b := range [][]byte{cp[:len(cp)/2], corrupt, nil} {
		if b == nil {
			if os.Remove(filepath.Join(dir, "checkpoint.json")) != nil {
				t.Fatal("remove")
			}
		} else {
			writeTest(t, dir, "checkpoint.json", b)
		}
		h := hooks()
		h.Restore = func(Record, Record, []byte) error { t.Fatal("corrupt restore"); return nil }
		n := 0
		h.Replay = func(Record) error { n++; return nil }
		x := openTest(t, dir, h)
		if n != 2 {
			t.Fatal("no full replay")
		}
		checkRetry(t, x, c)
		closeTest(t, x)
	}
}
