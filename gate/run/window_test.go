package run

import (
	"os"
	"testing"
)

func TestWindowBoundary(t *testing.T) {
	dir := root(t)
	p := plan(t, 4, "10ms")
	must(t, StartWindow(dir, p, Options{}, Window{Limit: 2}))
	st := await(t, dir, Stopped)
	if st.Completed != 2 || !st.Closed || exists(join(generationDir(dir, 1), "00000002.unit")) {
		t.Fatal(st)
	}
	first, err := Observe(dir, nil)
	must(t, err)
	if first.Birth == "" || first.Token == "" {
		t.Fatal("missing birth")
	}
	for _, w := range []Window{{From: 1, Limit: 4, Previous: first.Token}, {From: 2, Limit: 2, Previous: first.Token}, {From: 2, Limit: 4, Previous: "wrong"}, {Limit: 4}} {
		refused(t, StartWindow(dir, p, Options{}, w))
	}
	path := join(generationDir(dir, 1), "00000000.unit")
	before, err := os.Stat(path)
	must(t, err)
	must(t, StartWindow(dir, p, Options{}, Window{From: 2, Limit: 4, Previous: first.Token}))
	await(t, dir, Done)
	after, err := os.Stat(path)
	must(t, err)
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("rewrote prefix")
	}
	seal, err := Verify(dir)
	must(t, err)
	if seal.Count != 4 || seal.Plan != first.Seal.Plan {
		t.Fatal("changed plan")
	}
}

func TestWindowRejectsClear(t *testing.T) {
	for _, damage := range []bool{false, true} {
		dir := root(t)
		p := plan(t, 2, "10ms")
		p.Units[1].Argv[2] = "fail"
		must(t, StartWindow(dir, p, Options{}, Window{Limit: 2}))
		st := await(t, dir, Failed)
		if st.Completed != 1 {
			t.Fatal(st)
		}
		if damage {
			must(t, os.WriteFile(join(generationDir(dir, 1), "00000000.unit"), []byte("bad"), 0600))
		}
		n, err := Clear(dir, "generic retry")
		must(t, err)
		if n != 2 {
			t.Fatal("missing cleared generation")
		}
		refused(t, StartWindow(dir, p, Options{}, Window{Limit: 2}))
		_, err = Observe(dir, nil)
		refused(t, err)
	}
}
