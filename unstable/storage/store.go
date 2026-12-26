package storage

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"bge.invalid/engine/kernel/wire"
)

type journal interface {
	io.ReaderAt
	io.WriteCloser
	Sync() error
	Stat() (os.FileInfo, error)
}

type identity struct{ seat, id string }

type location struct {
	start, end            int64
	digest, requestDigest string
	lastSuccess           int64
}

// Store serializes file and index operations. H owns the wider critical
// section covering authorization, state, policy, persistence and publication.
type Store struct {
	crash          crashArm
	observer       cacheObserver
	mu             sync.Mutex
	dir, match     string
	lock           *os.File
	log            journal
	checkPins      func(Pins) error
	fault          error
	opened, marked bool
	skipCloseCache bool

	pins       Pins
	creation   int64
	seq, floor int64
	savedEnd   int64 // accepted checkpoint boundary, including trailing rejects
	head       location
	offsets    map[int64]location
	dedupe     map[identity]location
	rows       map[string][]Row
	prefix     []byte
}

func newStore(match string) *Store {
	return &Store{match: match, offsets: make(map[int64]location),
		dedupe: make(map[identity]location), rows: make(map[string][]Row)}
}

// Open acquires the match lock before inspecting any recovery material.
// No Store escapes if validation, pin checking or private replay fails.
func Open(dir, match string, recovery Recovery) (*Store, error) {
	if dir == "" || !wire.ValidID(match) || recovery.CheckPins == nil || recovery.Replay == nil {
		return nil, ErrInvalid
	}
	abs, err := filepath.Abs(dir)
	if err != nil || os.MkdirAll(abs, 0700) != nil {
		return nil, ErrStore
	}
	f, err := lock(filepath.Join(abs, "rules.lock"))
	if err != nil {
		return nil, err
	}
	s := newStore(match)
	s.dir, s.lock, s.checkPins = abs, f, recovery.CheckPins
	s.observer.begin()
	if err := s.recover(recovery); err != nil {
		s.Close()
		return nil, err
	}
	s.opened = true
	s.observer.opened()
	return s, nil
}

func (s *Store) Close() error {
	return s.close(true)
}

// Abort closes a suspended owner without recording a clean shutdown,
// including when publication failed after a successful append sync.
func (s *Store) Abort() error {
	return s.close(false)
}

func (s *Store) close(clean bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil
	}
	var err error
	var marker []byte
	if clean && s.opened && s.fault == nil && !s.marked && !s.skipCloseCache {
		marker = s.cleanBytes()
	}
	if s.log != nil && s.log.Close() != nil {
		err = ErrStore
	} else if len(marker) > 0 {
		s.markClean(marker)
	}
	if s.lock.Close() != nil {
		err = ErrStore
	}
	s.lock = nil
	s.fault = ErrStore
	if err == nil {
		s.observer.closed(s.dir)
	}
	return err
}

func (s *Store) events(seat string) int64 {
	rows := s.rows[seat]
	if len(rows) == 0 {
		return 0
	}
	return rows[len(rows)-1].Events
}

func (s *Store) prior(q wire.Request, hash string) (location, error) {
	loc, ok := s.dedupe[identity{q.Seat, q.CommandID}]
	if !ok {
		return location{}, nil
	}
	if loc.requestDigest != hash {
		return location{}, ErrIDReuse
	}
	return loc, ErrDuplicate
}

// Lookup requires H to have authorized both the command and projection
// under the match mutex. It never performs admission or a new transaction.
func (s *Store) Lookup(q wire.Request) (wire.Response, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var zero wire.Response
	if s.fault != nil {
		return zero, false, s.fault
	}
	if q.Match != s.match || !q.IsWrite() || q.Cmd == "table" || !wire.ValidID(q.Seat) || !wire.ValidCommandID(q.CommandID) {
		return zero, false, ErrInvalid
	}
	hash, err := wire.Digest(q)
	if err != nil {
		return zero, false, ErrInvalid
	}
	loc, err := s.prior(q, hash)
	if err != ErrDuplicate {
		return zero, false, err
	}
	r, err := s.read(loc.start)
	if err != nil {
		return zero, false, err
	}
	r.Result.Replayed = true
	return r.Result, true, nil
}

// Rows returns a detached private index for paging and undo.
func (s *Store) Rows(seat string) ([]Row, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return nil, s.fault
	}
	if !wire.ValidID(seat) {
		return nil, ErrInvalid
	}
	return slices.Clone(s.rows[seat]), nil
}

// Read accepts only verified record boundaries. Never send a Record to a seat.
func (s *Store) Read(offset int64) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return Record{}, s.fault
	}
	return s.read(offset)
}

func (s *Store) read(offset int64) (Record, error) {
	loc, ok := s.offsets[offset]
	if !ok {
		return Record{}, ErrInvalid
	}
	b := make([]byte, loc.end-loc.start)
	if _, err := s.log.ReadAt(b, offset); err == nil && b[len(b)-1] == '\n' && digest(b[:len(b)-1]) == loc.digest {
		d, r, err := decode(b[:len(b)-1])
		// Bind a returned record to both indexes, including for exact retries.
		if err == nil && r.Request.Match == s.match && loc.requestDigest == d.RequestDigest &&
			s.dedupe[identity{r.Request.Seat, r.Request.CommandID}] == loc {
			return r, nil
		}
	}
	s.fault = ErrStore
	return Record{}, ErrStore
}

// Append validates a detached copy and publishes no index entry before Sync.
// An uncertain write poisons this handle, even if a complete line reached disk.
func (s *Store) Append(r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return s.fault
	}
	b, err := encode(r, s.head.digest)
	if err != nil {
		return ErrInvalid
	}
	d, record, err := decode(b)
	if err != nil || record.Request.Match != s.match {
		return ErrInvalid
	}
	if _, err = s.prior(record.Request, d.RequestDigest); err != nil {
		return err
	}
	if err = s.validate(record); err != nil {
		return err
	}
	if record.Genesis != nil && s.checkPins(record.Genesis.Pins) != nil {
		return ErrPinned
	}
	info, err := s.log.Stat()
	if err != nil || info.Size() != s.head.end {
		s.fault = ErrStore
		return s.fault
	}
	packet := append(b, '\n')
	s.crash.at("before-append")
	s.crash.beforeAppend(s.log, packet)
	if n, err := s.log.Write(packet); err != nil || n != len(packet) {
		s.fault = ErrUnknown
		return s.fault
	}
	s.crash.at("written")
	if s.log.Sync() != nil {
		s.fault = ErrUnknown
		return s.fault
	}
	s.marked = false
	s.observer.appendSync()
	s.crash.afterSync()
	s.index(record, d.RequestDigest, b)
	return nil
}

func (s *Store) index(r Record, requestDigest string, b []byte) {
	start := s.head.end
	loc := location{start: start, end: start + int64(len(b)) + 1, digest: digest(b), requestDigest: requestDigest, lastSuccess: s.head.lastSuccess}
	if r.Genesis != nil {
		s.creation = start
		s.pins = r.Genesis.Pins
	}
	if step := r.Step; step != nil {
		loc.lastSuccess = start
		s.seq, s.floor = step.Seq, step.UndoFloor
		for seat, batch := range step.Batches {
			s.rows[seat] = append(s.rows[seat], Row{Offset: start, Seq: s.seq, Events: s.events(seat) + int64(len(batch))})
		}
	}
	s.head = loc
	s.offsets[start] = loc
	id := identity{r.Request.Seat, r.Request.CommandID}
	s.dedupe[id] = loc
	s.extendPrefix(loc, id, r.Step)
}
