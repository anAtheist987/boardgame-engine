package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"bge.invalid/engine/kernel/wire"
)

// Bump on ANY change to the accepted journal language, including wire,
// validation and index semantics. This is independent of the storage pin.
const verifierID = "bge-verified-prefix-v1"
const prefixVersion = verifierID + "\n"
const prefixLimit = 16 << 20 // Larger histories still have ordinary recovery.
const prefixFile = "rules.idx"

// Only called for a fully validated line (after Sync for new writes). Retain
// one appendable vector, never a snapshot per line. Bind the digests already
// computed from these bytes, not a later reread that might contain damage.
// The ordered widths include LF. ID alphabets exclude whitespace.
func (s *Store) extendPrefix(loc location, id identity, step *Step) {
	b := s.prefix
	if loc.start == 0 {
		b = []byte(prefixVersion + s.match + "\n")
	} else if b == nil {
		return // over budget
	}
	b = strconv.AppendInt(b, loc.end-loc.start, 10)
	for _, field := range []string{loc.digest, loc.requestDigest, id.seat, id.id} {
		b = append(b, ' ')
		b = append(b, field...)
	}
	if step != nil {
		for _, seat := range slices.Sorted(maps.Keys(step.Batches)) {
			b = append(b, ' ')
			b = append(b, seat...)
			b = append(b, ' ')
			b = strconv.AppendInt(b, int64(len(step.Batches[seat])), 10)
		}
	}
	s.prefix = append(b, '\n')
	if len(s.prefix) > prefixLimit {
		s.prefix = nil
	}
}

// Best effort, under the checkpoint lock. A crash can leave a temporary
// file or two generations that disagree. Neither can enable a prefix hit.
func (s *Store) writePrefix(durable bool) {
	if len(s.prefix) == 0 {
		return
	}
	f, err := os.CreateTemp(s.dir, ".rules-idx-*")
	if err != nil {
		return
	}
	s.crash.duringCacheWrite(f, s.prefix)
	name, synced, err := finishTemp(f, bytes.NewReader(s.prefix), durable)
	s.observer.indexSync(synced)
	if err != nil {
		return
	}
	defer os.Remove(name)
	if replace(name, filepath.Join(s.dir, prefixFile)) == nil {
		s.crash.afterCacheReplace()
	}
}

// Overlap independent checkpoint IO and decoding with speculative
// verification. The untrusted index is bounded by both file sizes.
func (s *Store) readCaches() *restorePoint {
	if s.observer.disabled() {
		return s.readCheckpoint()
	}
	done := make(chan *restorePoint, 1)
	go func() { done <- s.readCheckpoint() }()
	x := s.scanPrefix()
	p := <-done
	if p != nil && s.adoptPrefix(x, p) {
		s.observer.reused(s.seq, s.head.end)
	}
	return p
}

func (s *Store) scanPrefix() *Store {
	info, err := s.log.Stat()
	if err != nil || info.Size() == 0 {
		return nil
	}
	f, err := os.Open(filepath.Join(s.dir, prefixFile))
	if err != nil {
		return nil
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() <= 0 || stat.Size() > min(info.Size(), prefixLimit) {
		return nil
	}
	data := make([]byte, stat.Size())
	if _, err := io.ReadFull(f, data); err != nil {
		return nil
	}

	x := newStore(s.match)
	x.log = s.log
	lines := x.parsePrefix(string(data), info.Size(), s.observer.expectedVersion())
	if x.seq == 0 || x.head.end < int64(len(data)) || !verifyPrefix(x.log, lines, runtime.GOMAXPROCS(0)) {
		return nil
	}
	x.prefix = data
	return x
}

// Nothing is published on a miss. Even the read fault flag belongs to
// scratch until the checksum, every journal byte and both anchors agree.
func (s *Store) adoptPrefix(x *Store, p *restorePoint) bool {
	if x == nil || x.head.end != p.Offset || x.head.digest != p.Prefix || digest(x.prefix) != p.IndexDigest {
		return false
	}
	create, err := x.read(x.creation)
	if err != nil || create.Genesis == nil || create.Genesis.Pins != p.Pins ||
		s.observer.wrongPin() || s.validate(create) != nil {
		return false
	}
	at, err := x.read(x.head.lastSuccess)
	if err != nil || at.Step == nil || at.Step.Seq != x.seq || at.Request.Match != s.match ||
		at.Step.UndoFloor < 1 || at.Step.UndoFloor > x.seq {
		return false
	}
	p.create, p.at = create, at
	s.pins, s.creation, s.seq, s.floor = p.Pins, x.creation, x.seq, at.Step.UndoFloor
	s.head, s.offsets, s.dedupe, s.rows = x.head, x.offsets, x.dedupe, x.rows
	s.prefix = x.prefix
	return true
}

func (s *Store) loadPrefix(p *restorePoint) bool { return s.adoptPrefix(s.scanPrefix(), p) }

// The independent checkpoint checksum covers the hash of this whole
// vector. Derive all starts, successes, seat ranks and event totals again.
// Every success has a nonempty writer batch. A reject has no batches.
func (s *Store) parsePrefix(data string, end int64, version string) []location {
	data, ok := strings.CutPrefix(data, version+s.match+"\n")
	if !ok || version != prefixVersion {
		return nil
	}
	// Even the shortest row needs two digests. Bound reservations for
	// a malformed index full of newlines before allocating scratch.
	count := strings.Count(data, "\n")
	if count == 0 || count > len(data)/(2*digestLen) {
		return nil
	}
	s.offsets = make(map[int64]location, count)
	s.dedupe = make(map[identity]location, count)
	lines := make([]location, 0, count)
	for data != "" {
		line, rest, ok := strings.Cut(data, "\n")
		if !ok || strings.HasSuffix(line, " ") {
			return nil
		}
		data = rest
		// Each field is required and nonempty. A missing delimiter
		// leaves an empty string for the next field's validator.
		field := func() string {
			var value string
			value, line, _ = strings.Cut(line, " ")
			return value
		}
		width, err := strconv.ParseInt(field(), 10, 64)
		body, request := field(), field()
		start := s.head.end
		if err != nil || width <= 1 || width > end-start || !validDigest(body) || !validDigest(request) {
			return nil
		}
		id := identity{field(), field()}
		if _, dup := s.dedupe[id]; dup || !wire.ValidID(id.seat) || !wire.ValidCommandID(id.id) {
			return nil
		}
		loc := location{start, start + width, body, request, s.head.lastSuccess}
		if line != "" {
			if s.seq == 0 {
				s.creation = start
			}
			s.seq++
			loc.lastSuccess = start
			writer := false
			prev := ""
			for line != "" {
				seat := field()
				n, err := strconv.ParseInt(field(), 10, 64)
				total := s.events(seat)
				if err != nil || n <= 0 || n > wire.MaxInt-total || seat <= prev || !wire.ValidID(seat) {
					return nil
				}
				writer = writer || seat == id.seat
				s.rows[seat] = append(s.rows[seat], Row{Offset: start, Seq: s.seq, Events: total + n})
				prev = seat
			}
			if !writer {
				return nil
			}
		}
		s.head = loc
		s.offsets[start], s.dedupe[id] = loc, loc
		lines = append(lines, loc)
	}
	return lines
}

// One reader groups whole lines to keep reads contiguous even when records
// differ greatly in size. Hand off each buffer to exactly one worker and
// take it back only after verification. Never publish until all workers join.
func verifyPrefix(r io.ReaderAt, lines []location, workers int) bool {
	if len(lines) == 0 || workers < 1 {
		return false
	}
	// No gap or overlap may be hidden at a block boundary.
	var end int64
	for _, loc := range lines {
		if loc.start != end || loc.end <= end || loc.end-end < 2 {
			return false
		}
		end = loc.end
	}
	mib := 1 + (end-1)/(1<<20)
	workers = min(workers, len(lines), int(min(int64(4), mib)))
	const blockSize = 256 << 10
	type block struct {
		lines []location
		data  []byte
	}
	// There is one buffer per participant, including the reader. Even on
	// a miss the workers can always return all buffers without blocking.
	free := make(chan []byte, workers)
	jobs := make(chan block)
	var failed atomic.Bool
	check := func(job block) {
		if !failed.Load() && !verifyBlock(r, job.lines, job.data, &failed) {
			failed.Store(true)
		}
		free <- job.data
	}
	var wg sync.WaitGroup
	for range workers {
		free <- make([]byte, min(end, blockSize))
	}
	for i := 1; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				check(job)
			}
		}()
	}
	for len(lines) > 0 {
		buf := <-free
		if failed.Load() {
			break
		}
		start := lines[0].start
		n := 1
		for n < len(lines) && lines[n].end-start <= int64(cap(buf)) {
			n++
		}
		// An oversized record occupies a block alone. Its worker
		// finishes the remaining bytes with the same bounded buffer.
		buf = buf[:min(int64(cap(buf)), lines[n-1].end-start)]
		if got, err := r.ReadAt(buf, start); err != nil || got != len(buf) {
			failed.Store(true)
			break
		}
		job := block{lines[:n], buf}
		select {
		case jobs <- job:
		default:
			check(job) // all other workers busy, or running serially
		}
		lines = lines[n:]
	}
	close(jobs)
	wg.Wait()
	return !failed.Load()
}

func verifyBlock(r io.ReaderAt, lines []location, data []byte, failed *atomic.Bool) bool {
	h := sha256.New()
	var sum [sha256.Size]byte
	var hexSum [digestLen]byte
	copy(hexSum[:], "sha256:")
	for _, loc := range lines {
		h.Reset()
		left := loc.end - loc.start
		for left > int64(len(data)) {
			if failed.Load() || bytes.IndexByte(data, '\n') >= 0 {
				return false
			}
			h.Write(data)
			left -= int64(len(data))
			data = data[:min(int64(len(data)), left)]
			if n, err := r.ReadAt(data, loc.end-left); err != nil || n != len(data) {
				return false
			}
		}
		// Check for earlier LFs too, even if the digest matches.
		body := data[:left-1]
		if data[left-1] != '\n' || bytes.IndexByte(body, '\n') >= 0 {
			return false
		}
		h.Write(body)
		hex.Encode(hexSum[len("sha256:"):], h.Sum(sum[:0]))
		if string(hexSum[:]) != loc.digest {
			return false
		}
		data = data[left:]
	}
	return len(data) == 0
}
