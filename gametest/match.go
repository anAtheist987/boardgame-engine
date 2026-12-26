// Package gametest drives one deterministic, in-memory game as its seats.
// A Match is for serial use by one test. Fork before exploring another line.
// Requests use the principal role. Wait observes the current position immediately.
// Table, catalog, referee, transport and credential tests belong at the host.
package gametest

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/unstable/storage"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/wire"
)

type settings struct {
	id    string
	seed  [32]byte
	every int
}

// Option configures a new match.
type Option struct{ apply func(*settings) }

// Seed fixes game randomness. The default is all zeroes.
func Seed(seed [32]byte) Option { return Option{func(s *settings) { s.seed = seed }} }

// MatchID sets the ID used by New. The default is "test".
func MatchID(id string) Option { return Option{func(s *settings) { s.id = id }} }

// CheckpointEvery saves the latest checkpoint every n successful writes, including
// creation. Zero (the default) saves only on RestartFromCheckpoint.
func CheckpointEvery(n int) Option { return Option{func(s *settings) { s.every = n }} }

func options(t testing.TB, opts []Option) settings {
	t.Helper()
	s := settings{id: "test"}
	for _, o := range opts {
		o.apply(&s)
	}
	if s.every < 0 {
		t.Fatal("negative checkpoint interval")
	}
	return s
}

// Match owns a private, append-only history. Use the pointer returned by New.
type Match struct{ *match }

// Fault contains private, possibly secret provider diagnostics.
type Fault = exec.Fault

// LastFault returns a copy of the latest provider fault in this match.
// It is test evidence only and does not survive restart or fork.
func (m *Match) LastFault() (Fault, bool) { return exec.LastFault(m.engine) }

type match struct {
	t         testing.TB
	factory   game.Factory
	settings  settings
	engine    exec.Engine
	log       logbook
	cache     checkpoint
	next      int
	suspended bool
	hooks     hooks
}

// New creates the game as the first configured seat, failing on rejection.
func New(t testing.TB, f game.Factory, cfg wire.Config, opts ...Option) *Match {
	t.Helper()
	if len(cfg.Seats) == 0 {
		t.Fatal("game needs a seat")
	}
	s := options(t, opts)
	m, r := start(t, f, wire.Request{V: 1, Cmd: "new", Match: s.id, Game: f.Versions.Game, Config: &cfg, Seat: cfg.Seats[0], CommandID: "gametest_create_01"}, s)
	if !r.OK {
		t.Fatalf("new: %s", r.Reject.Code)
	}
	return m
}

// Start sends an explicit new packet, including its match and command IDs.
// Returns nil and the wire rejection on failure. The packet owns the match ID.
func Start(t testing.TB, f game.Factory, q wire.Request, opts ...Option) (*Match, wire.Response) {
	t.Helper()
	return start(t, f, q, options(t, opts))
}

func start(t testing.TB, f game.Factory, q wire.Request, s settings) (*Match, wire.Response) {
	t.Helper()
	if q.Cmd != "new" {
		return nil, wire.Failure("USAGE")
	}
	s.id = q.Match
	m := &Match{&match{t: t, factory: f, settings: s, log: newLog()}}
	r := m.Do(q)
	if !r.OK {
		return nil, r
	}
	return m, r
}

func (m *Match) open(q wire.Request) (exec.Engine, string) {
	f := m.factory
	if q.Game != f.Versions.Game {
		return nil, "UNSUPPORTED"
	}
	if f.Open == nil {
		return nil, "PROVIDER_FAULT"
	}
	pins := f.Versions
	if pins.Config != "" || pins.Storage != storage.StorageVersion {
		return nil, "RULES_PINNED"
	}
	e, err := f.Open(q.Match, *q.Config, m.settings.seed)
	if err != nil || e == nil {
		return nil, "PROVIDER_FAULT"
	}
	pins.Config, err = wire.Digest(q.Config)
	if err != nil || !pins.Matches(e.Pins()) {
		return nil, "RULES_PINNED"
	}
	return e, ""
}

// Do sends a complete request, preserving explicit IDs for retry tests.
// A denial is returned to the caller for assertion, just like a success.
func (m *Match) Do(q wire.Request) (r wire.Response) {
	m.t.Helper()
	b, err := wire.Canonical(q)
	if err != nil {
		return wire.Failure("USAGE")
	}
	q, err = wire.DecodeRequest(b)
	if err != nil {
		return wire.Failure(wire.ErrorCode(err))
	}
	if q.Match != m.settings.id || m.engine != nil && !slices.Contains(m.log.records[0].request.Config.Seats, q.Seat) ||
		strings.HasPrefix(q.Basis, "ctl.amend@") || q.Action != nil && q.Action.Kind == "amend" {
		return wire.Failure("NOT_YOURS")
	}
	if m.suspended {
		return wire.Failure("STORE_FAULT")
	}
	if q.Cmd == "table" || q.Cmd == "why" {
		return wire.Failure("UNSUPPORTED")
	}
	defer func() {
		if recover() != nil {
			r = wire.Failure("INTERNAL")
			if q.IsWrite() {
				r = m.suspend()
			}
		}
	}()
	e := m.engine
	if !q.IsWrite() {
		out := e.Prepare(q, nil)
		if out.Durable || out.Step != nil || out.Publish != nil || !transport.Matches(q, out.Result) {
			return wire.Failure("PROVIDER_FAULT")
		}
		return out.Result
	}
	if old, ok := m.log.lookup(q); ok {
		return old
	}
	if q.Cmd == "new" {
		if e != nil {
			return wire.Failure("EXISTS")
		}
		var code string
		e, code = m.open(q)
		if code != "" {
			return wire.Failure(code)
		}
	}
	if code := e.Check(q); code != "" {
		out := e.Prepare(q, nil)
		if !out.Durable && out.Result.Reject != nil && out.Result.Reject.Code == code {
			return out.Result
		}
		return wire.Failure(code)
	}
	out := e.Prepare(q, nil)
	r = out.Result
	if !transport.Matches(q, r) || r.Replayed || r.OK != (out.Step != nil) || r.OK != (out.Publish != nil) || r.OK && !out.Durable {
		return wire.Failure("PROVIDER_FAULT")
	}
	if !out.Durable {
		return r
	}
	if !m.log.valid(q, r, out.Step) {
		return wire.Failure("PROVIDER_FAULT")
	}
	if m.hooks.crash("append") {
		return m.suspend()
	}
	// The journal owns a frozen copy before the candidate can become visible.
	m.log.append(q, r, out.Step)
	if m.hooks.crash("synced") {
		return m.suspend()
	}
	if r.OK {
		if out.Publish() != nil {
			return m.suspend()
		}
		m.engine = e
		if m.hooks.checkpointCrash() {
			return m.suspend()
		}
		if n := m.settings.every; n > 0 && len(m.log.steps)%n == 0 {
			m.cache = m.snapshot()
		}
	}
	return r
}

func (m *Match) suspend() wire.Response {
	m.suspended = true
	return wire.Failure("OUTCOME_UNKNOWN")
}

// Must fails the test unless r is successful.
func (m *Match) Must(r wire.Response) wire.Response {
	m.t.Helper()
	if !r.OK {
		m.t.Fatalf("request failed: %v", r.Reject)
	}
	return r
}

// View returns a detached projection for seat.
func (m *Match) View(seat string) wire.View {
	m.t.Helper()
	return m.Must(m.Do(wire.Request{V: 1, Cmd: "view", Match: m.settings.id, Seat: seat})).Data.(wire.ViewData).View
}

// Prompts returns the seat's current choices.
func (m *Match) Prompts(seat string) []wire.Prompt {
	m.t.Helper()
	return m.View(seat).Prompts
}

// Expand returns the first page at path. Use Do for cursors or expected errors.
func (m *Match) Expand(seat, basis string, path wire.Path) wire.ActionNode {
	m.t.Helper()
	return m.Must(m.Do(wire.Request{V: 1, Cmd: "expand", Match: m.settings.id, Seat: seat, Basis: basis, Path: path})).Data.(wire.ExpandData).Node
}

func (m *Match) fresh(seat string) string {
	for {
		m.next++
		id := fmt.Sprintf("gametest_cmd_%08d", m.next)
		if _, used := m.log.byID[identity{seat, id}]; !used {
			return id
		}
	}
}

// Commit uses a fresh command ID. It does not assert success.
func (m *Match) Commit(seat, basis string, a wire.Action) wire.Response {
	m.t.Helper()
	return m.Do(wire.Request{V: 1, Cmd: "commit", Match: m.settings.id, Seat: seat, Basis: basis, Action: &a, CommandID: m.fresh(seat)})
}

// Canonical returns the complete client bytes, failing on encoding errors.
func Canonical(t testing.TB, r wire.Response) []byte {
	t.Helper()
	b, err := wire.Canonical(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// SamePosition compares complete checkpoint bytes, including private history.
func (m *Match) SamePosition(other *Match) bool {
	m.t.Helper()
	return bytes.Equal(m.snapshot().data, other.snapshot().data)
}

// Pins returns the versions bound to this match.
func (m *Match) Pins() game.Versions { return m.engine.Pins() }
