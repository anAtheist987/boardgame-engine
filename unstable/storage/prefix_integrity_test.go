package storage

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func TestPrefixSameSizeDamage(t *testing.T) {
	dir := t.TempDir()
	a, b, c, d := fixture(t)
	s := openTest(t, dir, hooks())
	appendTest(t, s, a, b, c)
	checkpointTest(t, s, "two")
	end, prev, rejectStart := s.head.end, s.head.digest, s.head.start
	appendTest(t, s, d)
	closeTest(t, s)
	path := filepath.Join(dir, "rules.jsonl")
	st, err := os.Stat(path)
	if err != nil || !prefixHit(t, dir, "m1") {
		t.Fatal("missing healthy prefix")
	}
	original := readFile(t, dir, "rules.jsonl")
	h := hooks()
	h.CheckPins = func(Pins) error { t.Fatal("checked pins before corruption"); return nil }
	h.Restore = func(Record, Record, []byte) error { t.Fatal("restored over corruption"); return nil }
	h.Replay = func(Record) error { t.Fatal("replayed over corruption"); return nil }
	for name, off := range map[string]int64{
		"first":       1,
		"first LF":    s.offsets[0].end - 1,
		"middle":      s.offsets[0].end + 16,
		"late":        end - 2,
		"frontier LF": end - 1,
		"tail":        end + 10,
	} {
		t.Run(name, func(t *testing.T) {
			log := bytes.Clone(original)
			log[off] ^= 1
			writeTest(t, dir, "rules.jsonl", log)
			if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
				t.Fatal(err)
			}
			now, err := os.Stat(path)
			if err != nil || now.Size() != st.Size() || !now.ModTime().Equal(st.ModTime()) {
				t.Fatal("stat mutation")
			}
			if prefixHit(t, dir, "m1") != (off >= end) {
				t.Fatal("wrong prefix verification result")
			}
			if got, err := Open(dir, "m1", h); err != ErrStore || got != nil {
				t.Fatal("accepted damage", err)
			}
			if !bytes.Equal(log, readFile(t, dir, "rules.jsonl")) {
				t.Fatal("changed damaged log")
			}
		})
	}
	// A valid line checksum and matching chain still require both typed
	// checks and duplicate detection against the recovered prefix.
	for name, mutate := range map[string]func(*Record){
		"duplicate": func(r *Record) {
			r.Request.CommandID = c.Request.CommandID
			r.Result.Receipt.CommandID = c.Request.CommandID
		},
		"wrong sequence": func(r *Record) { r.Step.Seq++ },
		"malformed fact": func(r *Record) { r.Step.Facts = []byte("[{}]") },
		"wrong receipt": func(r *Record) {
			r.Result.Receipt.Events = [2]int64{1, 1}
			r.Result.Data.(wire.WriteData).Events[0].EventID = 1
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, _, r := fixture(t)
			mutate(&r)
			line, err := encode(r, prev)
			if err != nil {
				t.Fatal(err)
			}
			log := bytes.Join([][]byte{original[:end], line, []byte("\ntorn")}, nil)
			writeTest(t, dir, "rules.jsonl", log)
			if !prefixHit(t, dir, "m1") {
				t.Fatal("test did not reach fast path")
			}
			if got, err := Open(dir, "m1", h); err != ErrStore || got != nil {
				t.Fatal("skipped history validation", err)
			}
			if !bytes.Equal(log, readFile(t, dir, "rules.jsonl")) {
				t.Fatal("quarantined before tail validation")
			}
		})
	}
	// A newer cache cannot extend a shorter journal. Only the unterminated
	// suffix may be quarantined, even if that suffix used to end in LF.
	writeTest(t, dir, "rules.jsonl", original[:end-1])
	h = hooks()
	h.Restore = func(Record, Record, []byte) error { t.Fatal("restored past end"); return nil }
	replayed := 0
	h.Replay = func(Record) error { replayed++; return nil }
	s = openTest(t, dir, h)
	if replayed != 2 || len(s.dedupe) != 2 || s.head.end != rejectStart {
		t.Fatal("wrong verified length")
	}
	checkRetry(t, s, b)
}

func TestPrefixStreaming(t *testing.T) {
	var log []byte
	var lines []location
	for _, size := range []int{1000, 256<<10 - 1, 256 << 10, 256<<10 + 1, 1 << 20, 2 << 20, 4, 1 << 19, 20} {
		body := bytes.Repeat([]byte{'x'}, size)
		start := int64(len(log))
		log = append(append(log, body...), '\n')
		lines = append(lines, location{start: start, end: int64(len(log)), digest: digest(body)})
	}
	for _, n := range []int{1, 4} {
		if !verifyPrefix(bytes.NewReader(log), lines, n) || verifyPrefix(bytes.NewReader(log[:len(log)-1]), lines, n) {
			t.Fatal("streamed boundary")
		}
		for _, loc := range lines {
			for _, pos := range []int64{loc.start, loc.end - 1} {
				log[pos] ^= 1
				if verifyPrefix(bytes.NewReader(log), lines, n) {
					t.Fatal("skipped byte", pos)
				}
				log[pos] ^= 1
			}
		}
	}
}

type prefixReadFault struct {
	io.ReaderAt
	at    int64
	short bool
}

func (r prefixReadFault) ReadAt(b []byte, off int64) (int, error) {
	n, err := r.ReaderAt.ReadAt(b, off)
	if off <= r.at && r.at < off+int64(n) {
		// Leave the correct bytes in the buffer in both cases. Neither
		// a short count nor a read error may be masked by a valid digest.
		if r.short {
			return n - 1, nil
		}
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

func TestPrefixReadBoundaries(t *testing.T) {
	const block = 256 << 10
	var lines []location
	var log []byte
	for _, size := range []int{17, block - 17, 3*block + 7, 2 << 20, 31, 1 << 20} {
		start := int64(len(log))
		body := bytes.Repeat([]byte{'a' + byte(len(lines))}, size-1)
		log = append(append(log, body...), '\n')
		lines = append(lines, location{start: start, end: int64(len(log)), digest: digest(body)})
	}
	r := bytes.NewReader(log)
	for _, workers := range []int{1, 2, 3, 4} {
		if !verifyPrefix(r, lines, workers) {
			t.Fatal("valid prefix missed", workers)
		}
		for _, at := range []int64{0, block, 2 * block, int64(len(log) - 1)} {
			for _, short := range []bool{false, true} {
				if verifyPrefix(prefixReadFault{r, at, short}, lines, workers) {
					t.Fatal("accepted read fault", workers, at, short)
				}
			}
		}
	}
	// An internal LF must still fail with a matching body digest, in
	// both the continuation and the final fragment of an oversized line.
	for _, at := range []int64{1, 2*block - 1, 2 * block, 4 * block} {
		i := 2
		if at == 1 {
			i = 0
		}
		old, loc := log[at], lines[i]
		log[at] = '\n'
		lines[i].digest = digest(log[loc.start : loc.end-1])
		if verifyPrefix(r, lines, 4) {
			t.Fatal("accepted interior LF", at)
		}
		log[at], lines[i] = old, loc
	}
	for _, delta := range []int64{-1, 1} {
		lines[2].start += delta
		if verifyPrefix(r, lines, 4) {
			t.Fatal("accepted noncontiguous widths")
		}
		lines[2].start -= delta
	}
}

func TestPrefixFieldValidation(t *testing.T) {
	d := digest(nil)
	const header = prefixVersion + "m1\n"
	base := "123 " + d + " " + d + " A demo_command_001"
	parse := func(row string) []location {
		return newStore("m1").parsePrefix(header+row+"\n", 123, prefixVersion)
	}
	for _, row := range []string{base, base + " A 2 B 1"} {
		if len(parse(row)) != 1 {
			t.Fatal("valid row rejected")
		}
	}
	for _, row := range []string{
		base + " ", base + " A", base + " A 1 ", base + " A  1",
		base + " B 1", base + " B 1 A 1", base + " A 2 A 1",
		base + " A 9007199254740992", base + " A 1 ! 1",
		base[:len(base)-1], strings.Replace(base, " A ", " # ", 1),
		strings.Replace(base, "123 ", "124 ", 1),
		strings.Replace(base, d, d[:7]+"A"+d[8:], 1),
		strings.ReplaceAll(base, d, d[:7]+"g"+d[8:]),
		strings.Repeat("\n", 1024), base + strings.Repeat(" ", 4096) + "1",
	} {
		if parse(row) != nil {
			t.Fatal("accepted malformed row")
		}
	}
}

func TestIndexReplacementFailure(t *testing.T) {
	dir := t.TempDir()
	a, b, _, _ := fixture(t)
	s := openTest(t, dir, hooks())
	appendTest(t, s, a)
	if err := os.Mkdir(filepath.Join(dir, prefixFile), 0700); err != nil {
		t.Fatal(err)
	}
	checkpointTest(t, s, "one")
	appendTest(t, s, b)
	closeTest(t, s)
	files, err := filepath.Glob(filepath.Join(dir, ".rules-idx-*"))
	if err != nil || len(files) != 0 || prefixHit(t, dir, "m1") {
		t.Fatal("failed replacement left usable index")
	}
	h := hooks()
	var restored, played int64
	h.Restore = func(_, at Record, _ []byte) error { restored = at.Step.Seq; return nil }
	h.Replay = func(r Record) error { played = r.Step.Seq; return nil }
	s = openTest(t, dir, h)
	if restored != 1 || played != 2 {
		t.Fatal("optional index failure damaged checkpoint")
	}
	checkRetry(t, s, a)
	checkRetry(t, s, b)
}
