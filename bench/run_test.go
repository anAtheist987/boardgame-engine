package bench

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func mustFail(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("negative control succeeded")
		}
	}()
	f()
}
func TestRank(t *testing.T) {
	x := []int64{4, 3, 1, 2}
	if Quantile(x, 50) != 2 || Quantile(x, 95) != 4 || x[0] != 4 {
		t.Fatal("nearest rank or mutation")
	}
	for i := range 20 {
		x = append(x, int64(i+5))
	}
	if Quantile(x[:20], 95) != 19 {
		t.Fatal("wrong tail rank")
	}
	mustFail(t, func() { Quantile(nil, 50) })
	mustFail(t, func() { Quantile(x, 101) })
}
func TestResponse(t *testing.T) {
	equal([]byte("ok\n"), []byte("ok\n"))
	for _, b := range [][]byte{nil, []byte("ok"), []byte("ok \n"), []byte("OK\n")} {
		mustFail(t, func() { equal([]byte("ok\n"), b) })
	}
	mustFail(t, func() { equal(nil, nil) })
	mustFail(t, func() { success(wire.Request{}, wire.Response{OK: true, Replayed: true}) })
}
func TestObserver(t *testing.T) {
	a := observation{true, 5000, 5000, 1, 1, 1, 1}
	b := observation{false, 0, 0, 5001, 5001, 1, 0}
	if !a.valid(true, true, 5000) || !b.valid(false, false, 5000) {
		t.Fatal("valid hit/miss refused")
	}
	if a.valid(false, true, 5000) || a.valid(true, false, 5000) || b.valid(true, false, 5000) || a.valid(true, true, 5001) {
		t.Fatal("wrong cache class, operation or depth")
	}
	for _, change := range []func(*observation){
		func(o *observation) { o.OpenSyncs = 0 },
		func(o *observation) { o.AppendSyncs = 0 },
		func(o *observation) { o.VerifiedPrefixSeq-- },
		func(o *observation) { o.RestoredSeq-- },
		func(o *observation) { o.FullLines = 0 },
		func(o *observation) { o.Replayed = 0 },
	} {
		v := a
		change(&v)
		if v.valid(true, true, 5000) {
			t.Fatal("invalid observation accepted")
		}
	}
}
func TestRewind(t *testing.T) {
	d := t.TempDir()
	m := filepath.Join(d, "store", "match-a")
	check(os.MkdirAll(m, 0700))
	for _, name := range []string{"rules.jsonl", "checkpoint.json", "rules.idx"} {
		check(os.WriteFile(filepath.Join(m, name), []byte("record\n"), 0600))
	}
	f := inspect(d)
	tmp := t.TempDir()
	dir := f.clone(tmp, false)
	dst := filepath.Join(dir, "match-a")
	if _, e := os.Stat(filepath.Join(dst, "rules.idx")); !os.IsNotExist(e) {
		t.Fatal("cached")
	}
	p := filepath.Join(dst, "rules.jsonl")
	check(os.WriteFile(p, []byte("record\nnext\n"), 0600))
	f.rewind(tmp, dir, false)
	if !bytes.Equal(read(p), []byte("record\n")) {
		t.Fatal("wrong prefix")
	}
	check(os.WriteFile(p, []byte("Record\nnext\n"), 0600))
	mustFail(t, func() { f.rewind(tmp, dir, false) })
	if hash(filepath.Join(m, "rules.jsonl")) != f.journal {
		t.Fatal("mutated source")
	}
}

func TestSeries(t *testing.T) {
	name := filepath.Join(t.TempDir(), "view")
	var order []int
	var meta [2][]string
	for i := range 2 {
		meta[i] = make([]string, 14)
		meta[i][0] = "a"
		meta[i][4] = strconv.Itoa(i)
	}
	runCell(name, 3, "persistent", func(round, side int) sample {
		order = append(order, side)
		return sample{NS: 10, Service: 7}
	}, meta)
	if !slices.Equal(order, []int{0, 1, 1, 0, 0, 1}) || !complete(name, 3, "persistent", meta) {
		t.Fatal("pairing")
	}
	if complete(name, 2, "persistent", meta) || complete(name, 3, "warm-cli", meta) {
		t.Fatal("count or mode drift")
	}
	p := name + ".csv"
	data := read(p)
	for _, col := range []int{0, 2, 4, 5, 6, 9, 10, 11, 12, 13, 14, 15, 16, 17} {
		rows, e := csv.NewReader(bytes.NewReader(data)).ReadAll()
		check(e)
		rows[2][col] = "bad"
		file, e := os.Create(p)
		check(e)
		check(csv.NewWriter(file).WriteAll(rows))
		check(file.Close())
		if complete(name, 3, "persistent", meta) {
			t.Errorf("accepted column %d drift", col)
		}
	}
	mustFail(t, func() {
		runCell(name+"-bad", 2, "cached", func(i, j int) sample {
			if j != 0 {
				equal([]byte("expected"), []byte("other"))
			}
			return sample{NS: 1}
		}, meta)
	})
	if _, e := os.Stat(name + "-bad.csv"); !os.IsNotExist(e) {
		t.Fatal("published partial cell")
	}
}
