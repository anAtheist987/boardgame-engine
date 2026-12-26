package host

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/lookup"
	"bge.invalid/engine/unstable/storage"
)

type edition struct{ game, pin string }

// Loading a verified index does not register a playable game.
type registry struct {
	root    string
	books   []string
	games   map[string]exec.Factory
	active  map[string]string
	indexes map[edition]*lookup.Snapshot
}

var ErrRegistration = errors.New("factory unavailable")

// Register freezes at first match access, so recovery and subsequent writes
// use exactly the same set of factories.
func (s *Server) Register(f exec.Factory) error {
	v := f.Versions
	if !wire.ValidID(v.Game) || f.Open == nil || (f.Privacy != "certified" && f.Privacy != "uncertified") ||
		v.Storage != storage.StorageVersion || v.Canon != kernel.CanonVersion || v.RNG != kernel.RNGVersion ||
		v.Config != "" || v.GameBuild == "" || v.ProviderBuild == "" || v.Data == "" || v.Index == "" || v.Ledger == "" {
		return ErrRegistration
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.done:
		return ErrRegistration
	default:
	}
	if _, ok := s.registry.games[v.Game]; ok || len(s.matches) > 0 {
		return ErrRegistration
	}
	s.registry.games[v.Game] = f
	return nil
}

// Both release and tagged binaries have a fixed installation layout. Never
// search the shell's current directory or ancestors for trusted data.
func installedRoot() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return InstalledRoot(exe)
}

// InstalledRoot recognizes the release and tagged binary layouts only.
func InstalledRoot(exe string) string {
	if !filepath.IsAbs(exe) || filepath.Clean(exe) != exe {
		return ""
	}
	dir := filepath.Dir(exe)
	if filepath.Base(dir) == "r1" {
		dir = filepath.Dir(dir)
	}
	if filepath.Base(dir) != "bin" {
		return ""
	}
	return filepath.Dir(dir)
}

func (s *Server) Games() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := slices.Sorted(maps.Keys(s.registry.games))
	if ids == nil {
		return []string{}
	}
	return ids
}

// LoadIndex admits a trusted active edition (empty expected pin), or restores
// a specific pinned one. Never call this with wire-supplied paths or pins.
func (s *Server) LoadIndex(root, game, expected string) (string, error) {
	game = strings.ToUpper(game)
	// These two indexes are built into lookup and read no files. A
	// relocated binary still has them, but must never search the caller's
	// working directory for a book.
	builtin := game == "BGE" || game == "DEMO"
	if (!filepath.IsAbs(root) && !(root == "" && builtin)) || !wire.ValidID(game) || !s.enter() {
		return "", ErrStore
	}
	defer s.active.Done()
	index, err := lookup.Open(root, game, expected)
	if err != nil {
		return "", ErrStore
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.registry.indexes == nil {
		s.registry.indexes = make(map[edition]*lookup.Snapshot)
		s.registry.active = make(map[string]string)
	}
	pin := index.Pin()
	s.registry.indexes[edition{game, pin}] = index
	if expected == "" {
		s.registry.active[game] = pin
	}
	return pin, nil
}

func (s *Server) index(game string, m *match) (*lookup.Snapshot, string) {
	game = strings.ToUpper(game)
	s.mu.Lock()
	pin := s.registry.active[game]
	bound := m != nil && m.engine != nil && strings.EqualFold(m.engine.Pins().Game, game)
	if bound {
		pin = m.engine.Pins().Index
	}
	index := s.registry.indexes[edition{game, pin}]
	root := s.registry.root
	s.mu.Unlock()
	if index != nil {
		return index, ""
	}
	if bound && pin == "" {
		return nil, "RULES_PINNED"
	}
	// Admit the built-in indexes and the approved offline books.
	if game != "BGE" && game != "DEMO" && !slices.Contains(s.registry.books, game) {
		if bound {
			return nil, "RULES_PINNED"
		}
		return nil, "UNSUPPORTED"
	}
	pin, err := s.LoadIndex(root, game, pin)
	if err != nil {
		return nil, "RULES_PINNED"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.registry.indexes[edition{game, pin}], ""
}

func positionless(data wire.Data) wire.Response {
	return wire.Response{V: wire.Version, OK: true, Data: data, Next: []string{},
		Now: wire.Now{Yours: []string{}, WaitingOn: []string{}, Where: []string{}}}
}

func (s *Server) catalog(r wire.Request, m *match) wire.Response {
	if r.Cmd == "doctor" && r.Game == "" {
		check := wire.Check{ID: "registry", OK: false, Code: "UNSUPPORTED"}
		if len(s.Games()) != 0 {
			check.OK = true
			check.Code = "OK"
		}
		return positionless(wire.DoctorData{Version: "v1", Checks: []wire.Check{check}})
	}
	if r.Cmd == "doctor" {
		s.mu.Lock()
		_, registered := s.registry.games[r.Game]
		s.mu.Unlock()
		if registered {
			return positionless(wire.DoctorData{Version: "v1", Checks: []wire.Check{{ID: "registry", OK: true, Code: "OK"}}})
		}
	}
	index, code := s.index(r.Game, m)
	if code != "" {
		return wire.Failure(code)
	}
	if r.Cmd == "doctor" {
		return positionless(wire.DoctorData{Version: "v1", Checks: []wire.Check{{ID: "index", OK: true, Code: "OK"}}})
	}
	var data wire.Data
	var reject *wire.Reject
	if r.Grep != nil {
		data, reject = index.Grep(*r.Grep, r.Regex)
	} else {
		data, reject = index.Rule(r.Ref)
	}
	if reject != nil {
		resp := wire.Failure(reject.Code)
		resp.Reject = reject
		return resp
	}
	return positionless(data)
}

func (s *Server) why(m *match, r wire.Request) wire.Response {
	index, code := s.index(m.engine.Pins().Game, m)
	if code != "" {
		return wire.Failure(code)
	}
	view := m.view(r.Seat)
	if !view.OK {
		return view
	}
	var data wire.WhyData
	var reject *wire.Reject
	if r.Ref != "" {
		data, reject = index.WhyRef(r.Ref)
	} else {
		after := r.EventID - 1
		page := m.read(wire.Request{V: 1, Cmd: "log", Match: m.id, Seat: r.Seat, After: &after, Limit: 1})
		events, ok := page.Data.(wire.LogData)
		if !ok || len(events.Events) != 1 || events.Events[0].EventID != r.EventID {
			return wire.Failure("UNKNOWN_REF")
		}
		data, reject = index.WhyEvent(events.Events[0], []wire.ChainStep{})
	}
	if reject != nil {
		resp := wire.Failure(reject.Code)
		resp.Reject = reject
		return resp
	}
	view.Data = data
	return view
}
