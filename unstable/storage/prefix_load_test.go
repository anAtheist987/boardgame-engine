//go:build storage_load

package storage

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"bge.invalid/engine/kernel/wire"
)

func referenceCheckpointBytes(c checkpoint, payload []byte) ([]byte, error) {
	c.Payload = base64.StdEncoding.EncodeToString(payload)
	c.Checksum = ""
	var err error
	c.Checksum, err = wire.Digest(c)
	if err != nil {
		return nil, err
	}
	return wire.Canonical(c)
}

// Approximate the reported 8.59 MB WR checkpoint with synthetic bytes.
// Alternate order on the same immutable packet, excluding file IO.
func TestCheckpointMicro(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, hooks())
	appendTest(t, s, loadRecord(t, 1))
	payload := bytes.Repeat([]byte{253, 255, 42}, 2147368)
	start := loadNow()
	if err := s.Checkpoint(payload); err != nil {
		t.Fatal(err)
	}
	write := loadNow().Sub(start)
	closeTest(t, s)
	data := readFile(t, dir, "checkpoint.json")
	t.Logf("file=%d decoded=%d Checkpoint=%v", len(data), len(payload), write)
	ref := referenceCheckpoint(data)
	if ref == nil {
		t.Fatal("incompatible checkpoint")
	}
	var times [4][]time.Duration
	for i := 0; i < 6; i++ {
		for j := 0; j < 2; j++ {
			k := (i + j) % 2
			read := []func([]byte) *restorePoint{referenceCheckpoint, decodeCheckpoint}[k]
			start = loadNow()
			got := read(data)
			times[k] = append(times[k], loadNow().Sub(start))
			if got == nil || !bytes.Equal(payload, got.payload) {
				t.Fatal("incorrect checkpoint payload")
			}
		}
		for j := 0; j < 2; j++ {
			k := (i + j) % 2
			encode := []func(checkpoint, []byte) ([]byte, error){referenceCheckpointBytes, encodeCheckpoint}[k]
			start = loadNow()
			raw, err := encode(ref.checkpoint, payload)
			times[k+2] = append(times[k+2], loadNow().Sub(start))
			if err != nil || !bytes.Equal(raw, data) {
				t.Fatal("different checkpoint encoding")
			}
		}
	}
	for k, samples := range times {
		slices.Sort(samples)
		t.Logf("%s min=%v median=%v max=%v", []string{"old read", "new read", "old encode", "new encode"}[k],
			samples[0], (samples[2]+samples[3])/2, samples[5])
	}
}

// Single observations, warm OS caches, same process. Exercise actual Append,
// Checkpoint, Open and Lookup. No loop over processes and no percentile claim.
// The optional arguments select the first checkpoint and projection padding.
func TestPrefixMicro(t *testing.T) {
	frontier, padding := 128, 32<<10
	if n := len(os.Args); n >= 4 && os.Args[n-3] == "--" {
		var err1, err2 error
		frontier, err1 = strconv.Atoi(os.Args[n-2])
		padding, err2 = strconv.Atoi(os.Args[n-1])
		if err1 != nil || err2 != nil || frontier < 32 || frontier > loadWrites-32 ||
			frontier%32 != 0 || padding < 0 || padding > 64<<10 {
			t.Fatal("expected a multiple of 32 in 32..4960 and 0..65536 padding bytes")
		}
	}
	// The explicit one- and four-worker probes below also run on one P.
	t.Logf("GOMAXPROCS=%d", runtime.GOMAXPROCS(0))
	dir := t.TempDir()
	pad := bytes.Repeat([]byte("p"), padding)
	record := func(seq int) Record {
		r := loadRecord(t, int64(seq))
		if padding > 0 {
			p := r.Step.Projections
			p = append(p[:len(p)-1], []byte(",\"pad\":\"")...)
			p = append(p, pad...)
			r.Step.Projections = append(p, '"', '}')
		}
		return r
	}
	remove := func(name string) {
		t.Helper()
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	s := openTest(t, dir, hooks())
	for i := 1; i <= frontier; i++ {
		appendTest(t, s, record(i))
		if i%32 == 0 {
			checkpointTest(t, s, fmt.Sprint(i))
		}
	}
	closeTest(t, s)
	if !prefixHit(t, dir, "m1") {
		t.Fatal("initial prefix miss")
	}
	cp, idx := readFile(t, dir, "checkpoint.json"), readFile(t, dir, prefixFile)
	lines := newStore("m1").parsePrefix(string(idx), s.head.end, prefixVersion)
	if len(lines) != frontier {
		t.Fatal("missing lines")
	}
	t.Logf("frontier=%d prefix=%d index=%d checkpoint=%d", frontier, s.head.end, len(idx), len(cp))
	// Isolate streaming cost from validation, restore and append. Hold
	// the match lock for these read-only probes as for ordinary recovery.
	lockFile, err := lock(filepath.Join(dir, "rules.lock"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(dir, "rules.jsonl"))
	if err != nil {
		lockFile.Close()
		t.Fatal(err)
	}
	for _, workers := range []int{1, 4} {
		start := loadNow()
		hit := verifyPrefix(f, lines, workers)
		elapsed := loadNow().Sub(start)
		if !hit {
			t.Error("verification miss")
		}
		t.Logf("workers=%d read+verify=%v", workers, elapsed)
	}
	err = f.Close()
	if lockFile.Close() != nil || err != nil {
		t.Fatal("probe close")
	}

	for _, tail := range []int{0, 31} {
		if tail != 0 {
			s = openTest(t, dir, hooks())
			for i := 1; i <= tail; i++ {
				appendTest(t, s, record(frontier+i))
			}
			closeTest(t, s)
		}
		for _, mode := range []string{"healthy", "corrupt", "missing", "journal-only"} {
			switch mode {
			case "corrupt":
				bad := bytes.Clone(idx)
				bad[len(bad)/2] ^= 1
				writeTest(t, dir, prefixFile, bad)
			case "missing":
				remove(prefixFile)
			case "journal-only":
				remove("checkpoint.json")
			}
			var position int64
			h := hooks()
			h.Restore = func(create, at Record, payload []byte) error {
				if create.Genesis == nil || position != 0 || mode == "journal-only" || at.Step.Seq != int64(frontier) || digest(payload) != at.Step.StateHash {
					t.Fatal("bad frontier")
				}
				position = at.Step.Seq
				return nil
			}
			h.Replay = func(r Record) error {
				position++
				if r.Step.Seq != position || digest([]byte(fmt.Sprint(position))) != r.Step.StateHash {
					t.Fatal("bad tail")
				}
				return nil
			}
			start := loadNow()
			got, err := Open(dir, "m1", h)
			elapsed := loadNow().Sub(start)
			if err != nil {
				t.Fatal(err)
			}
			if position != int64(frontier+tail) || got.seq != position || !reflect.DeepEqual(got.rows, s.rows) ||
				!reflect.DeepEqual(got.dedupe, s.dedupe) || !reflect.DeepEqual(got.offsets, s.offsets) {
				t.Fatal("different recovery")
			}
			checkRetry(t, got, record(frontier/2))
			closeTest(t, got)
			t.Logf("tail=%d mode=%s Open=%v", tail, mode, elapsed)
		}
		writeTest(t, dir, prefixFile, idx)
		writeTest(t, dir, "checkpoint.json", cp)
	}
	h := hooks()
	h.Restore = func(_, at Record, _ []byte) error {
		if at.Step.Seq != int64(frontier) {
			t.Fatal("unexpected restore")
		}
		return nil
	}
	last := record(frontier + 32)
	payload := []byte(fmt.Sprint(frontier + 32))
	start := loadNow()
	s, err = Open(dir, "m1", h)
	opened := loadNow()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append(last); err != nil {
		t.Fatal(err)
	}
	written := loadNow()
	if err := s.Checkpoint(payload); err != nil {
		t.Fatal(err)
	}
	done := loadNow()
	closeTest(t, s)
	if !prefixHit(t, dir, "m1") {
		t.Fatal("extended prefix miss")
	}
	h.Restore = func(_, at Record, data []byte) error {
		if at.Step.Seq != last.Step.Seq || !bytes.Equal(payload, data) {
			t.Fatal("wrong new checkpoint")
		}
		return nil
	}
	h.Replay = func(Record) error { t.Fatal("missing checkpoint"); return nil }
	checkRetry(t, openTest(t, dir, h), last)
	t.Logf("write Open=%v Append=%v Checkpoint=%v total=%v", opened.Sub(start), written.Sub(opened), done.Sub(written), done.Sub(start))
}
