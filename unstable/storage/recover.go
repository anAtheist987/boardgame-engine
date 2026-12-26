package storage

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"

	"bge.invalid/engine/kernel/wire"
)

func (s *Store) recover(h Recovery) error {
	return s.recoverWithBarrier(h, func(log journal, dir string) error {
		return openBarrier(log, dir, syncDir)
	})
}

func (s *Store) recoverWithBarrier(h Recovery, barrier func(journal, string) error) error {
	path := filepath.Join(s.dir, "rules.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return ErrStore
	}
	s.log = f
	var point *restorePoint
	if h.Restore != nil {
		point = s.readCaches()
	}
	// A miss leaves head at zero. Run the same typed verifier for every
	// byte beyond the rechecked prefix, including any complete rejects.
	tail := io.NewSectionReader(f, s.head.end, math.MaxInt64-s.head.end)
	reader := bufio.NewReaderSize(tail, 64<<10)
	var batch [][]byte
	size := 0
	for {
		packet, err := reader.ReadBytes('\n')
		if err == nil {
			batch = append(batch, packet[:len(packet)-1])
			size += len(packet)
			// Bound read-ahead without imposing a limit on a single line.
			if len(batch) < 64 && size < 128<<10 {
				continue
			}
		}
		if err := s.verifyBatch(batch); err != nil {
			return err
		}
		s.observer.checked(len(batch))
		batch, size = nil, 0
		if err == io.EOF {
			if len(packet) > 0 && s.quarantine(path, packet) != nil {
				return ErrStore
			}
			break
		}
		if err != nil {
			return ErrStore
		}
	}
	s.marked = s.cleanMatch()
	// Quarantine may have replaced the file. Capture the current handle,
	// never the pre-quarantine one, and no mutable Store fields.
	log, dir := s.log, s.dir
	if s.marked {
		// Renaming the containing directory can preserve the entire hint.
		// Only the journal bytes are known to have been synced.
		log = nil
	}
	return s.rebuildWhileSyncing(h, point, func() error { return barrier(log, dir) })
}

func openBarrier(log journal, dir string, syncDirectory func(string) error) error {
	if log != nil && log.Sync() != nil {
		return ErrStore
	}
	if syncDirectory(dir) != nil || syncDirectory(filepath.Dir(dir)) != nil {
		return ErrStore
	}
	return nil
}

// A complete line can survive a process exit just before Sync. Rebuild
// privately, joining even on pin/replay failure before releasing the lock.
func (s *Store) rebuildWhileSyncing(h Recovery, point *restorePoint, barrier func() error) (err error) {
	done := make(chan error, 1)
	go func() { done <- barrier() }()
	defer func() {
		if <-done != nil {
			s.fault, err = ErrStore, ErrStore
		} else if !s.marked {
			// The observer counts file syncs only.
			s.observer.openSync()
		}
	}()
	return s.rebuild(h, point)
}

func (s *Store) rebuild(h Recovery, point *restorePoint) error {
	if s.seq == 0 {
		return nil
	}
	if h.CheckPins(s.pins) != nil {
		return ErrPinned
	}
	offset, err := s.restore(h, point)
	if err != nil {
		return err
	}
	// Earlier rejected setup attempts have dedupe entries but no game state.
	offset = max(offset, s.creation)
	for offset < s.head.end {
		r, err := s.read(offset)
		if err != nil {
			return err
		}
		if r.Step != nil {
			if h.Replay(r) != nil {
				return ErrPinned
			}
			s.observer.replayed()
		}
		offset = s.offsets[offset].end
	}
	return nil
}

// Decode independent packets only. Join before examining any errors or
// touching the Store so the first failure and all indexes stay in log order.
func (s *Store) verifyBatch(batch [][]byte) error {
	type decoded struct {
		d   line
		r   Record
		err error
	}
	results := make([]decoded, len(batch))
	workers := min(4, runtime.GOMAXPROCS(0))
	// Let each worker take the next available line. A large record or
	// delayed worker need not hold up every fourth packet in the batch.
	var next atomic.Int32
	run := func() {
		var p lineDecoder
		for {
			i := int(next.Add(1)) - 1
			if i >= len(batch) {
				return
			}
			x := &results[i]
			x.d, x.r, x.err = p.decode(batch[i])
			if x.err == nil {
				x.err = validateStep(x.r.Step)
			}
			if x.err != nil {
				return // Later packets on this worker cannot affect the first error.
			}
		}
	}
	var wg sync.WaitGroup
	for i := 1; i < min(workers, len(batch)); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run()
		}()
	}
	run()
	wg.Wait()
	for i, b := range batch {
		x := &results[i]
		if x.err != nil {
			return ErrStore
		}
		if err := s.verify(b, x.d, x.r); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) verify(b []byte, d line, r Record) error {
	if s.head.end == 0 {
		if d.Prev != nil {
			return ErrStore
		}
	} else if d.Prev == nil || *d.Prev != s.head.digest {
		return ErrStore
	}
	if _, err := s.prior(r.Request, d.RequestDigest); err != nil {
		return ErrStore
	}
	if err := s.validateHistory(r); err != nil {
		if err == ErrPinned {
			return ErrPinned
		}
		return ErrStore
	}
	s.index(r, d.RequestDigest, b)
	return nil
}

// Persist the exact tail before replacing the log with a byte-for-byte
// copy of its verified prefix. Crashes may leave extra evidence, never a
// half-installed prefix. Windows requires closing the old file before rename.
func (s *Store) quarantine(path string, tail []byte) error {
	if _, _, err := writeTemp(s.dir, "rules.torn-*", bytes.NewReader(tail)); err != nil {
		return err
	}
	s.observer.openSync() // evidence file
	if syncDir(s.dir) != nil {
		return ErrStore
	}
	prefix, _, err := writeTemp(s.dir, ".prefix-*", io.NewSectionReader(s.log, 0, s.head.end))
	if err != nil {
		return err
	}
	s.observer.openSync() // replacement journal
	defer os.Remove(prefix)
	info, err := os.Stat(prefix)
	if err != nil || info.Size() != s.head.end || s.log.Close() != nil {
		return ErrStore
	}
	s.log = nil
	if replace(prefix, path) != nil || syncDir(s.dir) != nil {
		return ErrStore
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return ErrStore
	}
	s.log = f
	return nil
}

func writeTemp(dir, pattern string, src io.Reader) (string, bool, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", false, ErrStore
	}
	return finishTemp(f, src, true)
}

// Report successful Sync even if a subsequent Close or replacement fails.
func finishTemp(f *os.File, src io.Reader, durable bool) (string, bool, error) {
	_, err := io.Copy(f, src)
	if err == nil && durable {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		os.Remove(f.Name())
		return "", durable && err == nil, ErrStore
	}
	return f.Name(), durable, nil
}

type checkpoint struct {
	Pins        Pins   `json:"pins"`
	Offset      int64  `json:"offset"`
	Prefix      string `json:"prefix"`
	Payload     string `json:"payload"`
	IndexDigest string `json:"indexDigest,omitempty"`
	Checksum    string `json:"checksum,omitempty"`
}

// Checkpoint installs an optional restore cache at the confirmed head.
// Failure leaves rules.jsonl authoritative, with no uncertain transaction.
func (s *Store) Checkpoint(payload []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkpoint(payload, true)
}

// SaveHead refreshes the optional cache at shutdown. The host holds its
// match lock and supplies the published sequence. Use the byte offset for
// freshness because a logged denial advances the head without advancing seq.
func (s *Store) SaveHead(seq int64, snapshot func() ([]byte, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return s.fault
	}
	if seq != s.seq || seq == 0 || snapshot == nil {
		return ErrInvalid
	}
	// Creation alone has no decisions to catch up. Keep the clean marker
	// but defer the first automatic pair until another record exists.
	// Count records, not successes: a denial also needs indexing.
	if s.skipCloseCache || s.savedEnd == s.head.end || len(s.offsets) == 1 {
		return nil
	}
	image, err := snapshot()
	if err != nil {
		return ErrInvalid
	}
	return s.checkpoint(image, false)
}

func (s *Store) checkpoint(payload []byte, durable bool) error {
	if s.fault != nil {
		return s.fault
	}
	if s.seq == 0 || len(payload) == 0 {
		return ErrInvalid
	}
	c := checkpoint{Pins: s.pins, Offset: s.head.end, Prefix: s.head.digest}
	if len(s.prefix) != 0 {
		c.IndexDigest = digest(s.prefix)
	}
	b, err := encodeCheckpoint(c, payload)
	if err != nil {
		return ErrInvalid
	}
	f, err := os.CreateTemp(s.dir, ".checkpoint-*")
	if err != nil {
		return ErrStore
	}
	if !durable {
		s.crash.duringWrite("head-write", f, b)
	}
	temp, synced, err := finishTemp(f, bytes.NewReader(b), durable)
	s.observer.checkpointSync(synced)
	if err != nil {
		return err
	}
	defer os.Remove(temp)
	s.crash.beforeReplace()
	// Publish independently. Missing or mismatched bytes only cost a scan.
	s.writePrefix(durable)
	if replace(temp, filepath.Join(s.dir, "checkpoint.json")) != nil || durable && syncDir(s.dir) != nil {
		return ErrStore
	}
	if !durable {
		s.crash.at("head-replace")
	}
	s.savedEnd = s.head.end
	return nil
}

type restorePoint struct {
	checkpoint
	payload    []byte
	create, at Record
}

const checksumStart = `{"checksum":"`
const payloadStart = `,"payload":"`

// Canonicalize all metadata once with a fixed-width checksum placeholder.
// Standard padded base64 needs no JSON escaping. Encode directly into the
// final packet and hash exactly the unsigned bytes the reader will verify.
func encodeCheckpoint(c checkpoint, payload []byte) ([]byte, error) {
	c.Checksum, c.Payload = digest(nil), ""
	envelope, err := wire.Canonical(c)
	if err != nil {
		return nil, ErrInvalid
	}
	_, after, ok := bytes.Cut(envelope, []byte(payloadStart))
	if !ok || len(after) == 0 || after[0] != '"' {
		return nil, ErrInvalid
	}
	b := make([]byte, 0, len(envelope)+base64.StdEncoding.EncodedLen(len(payload)))
	b = append(b, envelope[:len(envelope)-len(after)]...)
	b = base64.StdEncoding.AppendEncode(b, payload)
	b = append(b, after...)
	sum := checkpointSum(b, c.Checksum)
	if sum == "" {
		return nil, ErrInvalid
	}
	copy(b[len(checksumStart):], sum)
	return b, nil
}

// checksum sorts first. Temporarily restore the opening brace at the comma
// in this private buffer, so the hash covers the original encoded payload.
func checkpointSum(b []byte, current string) string {
	head := []byte(checksumStart + current + `",`)
	if !bytes.HasPrefix(b, head) {
		return ""
	}
	unsigned := b[len(head)-1:]
	unsigned[0] = '{'
	sum := digest(unsigned)
	unsigned[0] = ','
	return sum
}

// Check the independent checkpoint before considering any index bytes.
// No host callback runs until all complete journal lines pass verification.
func (s *Store) readCheckpoint() *restorePoint {
	b, err := os.ReadFile(filepath.Join(s.dir, "checkpoint.json"))
	if err != nil {
		return nil
	}
	return decodeCheckpoint(b)
}

// Only the payload is omitted from the typed canonical comparison. Strict
// padded base64 with no CR/LF has exactly one spelling and contains no
// JSON escapes. Replacing it with the empty string keeps both quotes and
// every other byte, including member order, in the comparison.
func decodeCheckpoint(b []byte) *restorePoint {
	_, rest, ok := bytes.Cut(b, []byte(payloadStart))
	if !ok {
		return nil
	}
	n := bytes.IndexByte(rest, '"')
	if n <= 0 {
		return nil
	}
	encoded := rest[:n]
	envelope := make([]byte, 0, len(b)-n)
	envelope = append(envelope, b[:len(b)-len(rest)]...)
	envelope = append(envelope, rest[n:]...)
	var c checkpoint
	if json.Unmarshal(envelope, &c) != nil || c.Offset <= 0 || c.Payload != "" || !validDigest(c.Checksum) {
		return nil
	}
	canonical, err := wire.Canonical(c)
	if err != nil || !bytes.Equal(canonical, envelope) {
		return nil
	}
	// The canonical envelope places the checksum comma before the
	// payload. Only that comma is temporarily changed by checkpointSum.
	// Overlap independent decoding with hashing. Bound speculative
	// allocation on a corrupt file. Larger checkpoints still work serially.
	var payload []byte
	if n >= 1<<20 && n <= 16<<20 && runtime.GOMAXPROCS(0) > 1 {
		decoded := make(chan []byte)
		go func() { decoded <- decodePayload(encoded) }()
		valid := checkpointSum(b, c.Checksum) == c.Checksum
		payload = <-decoded
		if !valid {
			return nil
		}
	} else if checkpointSum(b, c.Checksum) == c.Checksum {
		payload = decodePayload(encoded)
	}
	if len(payload) == 0 {
		return nil
	}
	return &restorePoint{checkpoint: c, payload: payload}
}

func decodePayload(encoded []byte) []byte {
	if bytes.IndexByte(encoded, '\r') >= 0 || bytes.IndexByte(encoded, '\n') >= 0 {
		return nil
	}
	payload := make([]byte, base64.StdEncoding.DecodedLen(len(encoded)))
	size, err := base64.StdEncoding.Strict().Decode(payload, encoded)
	if err != nil {
		return nil
	}
	return payload[:size]
}

// Invalid caches are misses. Errors reading verified log material are fatal.
func (s *Store) restore(h Recovery, p *restorePoint) (int64, error) {
	if p == nil || p.Pins != s.pins || p.Offset <= s.creation || p.Offset > s.head.end {
		return 0, nil
	}
	if p.create.Genesis == nil {
		for _, loc := range s.offsets {
			if loc.end != p.Offset || loc.digest != p.Prefix {
				continue
			}
			var err error
			p.create, err = s.read(s.creation)
			if err != nil {
				return 0, err
			}
			p.at, err = s.read(loc.lastSuccess)
			if err != nil {
				return 0, err
			}
			break
		}
	}
	if p.create.Genesis != nil {
		seq := p.at.Step.Seq
		if h.Restore(p.create, p.at, p.payload) == nil {
			s.savedEnd = p.Offset
			s.observer.restored(seq)
			return p.Offset, nil
		}
	}
	return 0, nil
}
