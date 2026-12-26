package table

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"time"

	"bge.invalid/engine/kernel/wire"
)

// Store owns a single match's private table snapshot. Load returns no
// bytes on first use. SaveSync atomically installs and syncs a replacement.
// Any error may mean that the replacement already reached stable storage.
type Store interface {
	Load() ([]byte, error)
	SaveSync([]byte) error
}

type Config struct {
	Match     wire.ID
	Now       func() time.Time
	Store     Store
	Catalog   Catalog
	Uncertain bool
}

type Service struct {
	state     snapshot
	store     Store
	catalog   Catalog
	clock     func() time.Time
	last      time.Time
	frozen    bool
	grants    map[*Grant]bool // value records a fresh view on this connection
	leases    map[string]time.Time
	protected time.Time
}

// Snapshots are immutable once installed. No grants, time readings, game
// state or rules journal enter this file.
type snapshot struct {
	Version int
	Match   string
	Seats   map[string]seat
	Rooms   map[string]room
	Serial  int64 // private membership generation, never a message ID
}

type seat struct {
	Policy   wire.Policy
	Activity bool
	Sent     map[string]int
	Results  map[string]record
}

type record struct {
	Digest string
	Room   int64
	Reply  json.RawMessage
}

type file struct {
	Body json.RawMessage
	Sum  [sha256.Size]byte
}

var (
	validID  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,95}$`).MatchString
	errStore = errors.New("table storage unavailable")
)

func Open(c Config) (*Service, error) {
	if c.Store == nil || !validID(c.Match) {
		return nil, errStore
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	s := &Service{
		store: c.Store, clock: c.Now, catalog: maps.Clone(c.Catalog),
		grants: make(map[*Grant]bool), leases: make(map[string]time.Time),
		state: snapshot{Version: 1, Match: c.Match, Seats: map[string]seat{}, Rooms: map[string]room{}},
	}
	packet, err := c.Store.Load()
	if err != nil || len(packet) != 0 && !s.restore(packet, c.Match) {
		return nil, errStore
	}
	until := s.now().Add(lease)
	if c.Uncertain {
		s.protected = until
	}
	for id, st := range s.state.Seats {
		if st.Activity {
			s.leases[id] = until
		}
	}
	return s, nil
}

func (s *Service) restore(packet []byte, match string) bool {
	var f file
	if json.Unmarshal(packet, &f) != nil || sha256.Sum256(f.Body) != f.Sum {
		return false
	}
	var snap snapshot
	d := json.NewDecoder(bytes.NewReader(f.Body))
	d.UseNumber() // Scalar orders must never become floating point
	d.DisallowUnknownFields()
	if d.Decode(&snap) != nil || snap.Version != 1 || snap.Match != match || snap.Seats == nil || snap.Rooms == nil {
		return false
	}
	for id, st := range snap.Seats {
		for i, o := range st.Policy.Orders {
			if n, ok := o.Value.(json.Number); ok {
				v, err := n.Int64()
				if err != nil {
					return false
				}
				st.Policy.Orders[i].Value = v
			}
		}
		if !validID(id) || !s.catalog.accepts(st.Policy) {
			return false
		}
		for key, result := range st.Results {
			reply, err := wire.DecodeResponse(result.Reply)
			if err != nil || !reply.OK || reply.Replayed || reply.Receipt != nil || ackID(reply.Data) != key {
				return false
			}
		}
	}
	s.state = snap
	return true
}

func ackID(data wire.Data) string {
	switch d := data.(type) {
	case wire.SendData:
		return d.Ack.CommandID
	case wire.ActivityData:
		return d.Ack.CommandID
	case wire.ConfigureData:
		return d.Ack.CommandID
	case wire.RevokeData:
		return d.Ack.CommandID
	}
	return ""
}

func (s *Service) save(next snapshot, grant *Grant) string {
	body, err := json.Marshal(next)
	if err != nil {
		return "INTERNAL"
	}
	packet, err := json.Marshal(file{Body: body, Sum: sha256.Sum256(body)})
	if err != nil {
		return "INTERNAL"
	}
	// Operator room changes have no grant. For a seat write, check the
	// deadline after snapshot encoding and immediately before durability.
	if grant != nil && !s.live(grant) {
		return denied
	}
	if s.store.SaveSync(packet) != nil {
		s.frozen = true
		for g := range s.grants {
			s.RevokeLocked(g)
		}
		return "OUTCOME_UNKNOWN"
	}
	s.state = next
	return ""
}

func (snap snapshot) seat(id string) seat {
	st, ok := snap.Seats[id]
	if !ok {
		st.Policy = wire.Policy{Level: "L2", Overrides: map[string]string{}, Orders: []wire.Order{}}
		st.Sent = map[string]int{}
		st.Results = map[string]record{}
	}
	return st
}
