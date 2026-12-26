package host

import (
	"errors"

	"bge.invalid/engine/unstable/storage"
	"bge.invalid/engine/kernel/exec"
)

type frontier struct {
	engine exec.Engine
	seats  []string
}

// Only a fully verified frontier can replace the confirmed one. Replaying
// genesis always starts fresh, including after a discarded checkpoint.
func (m *match) recovery(scratch *frontier) storage.Recovery {
	open := func(create storage.Record) error {
		if create.Genesis == nil || create.Request.Config == nil {
			return storage.ErrPinned
		}
		e, code := m.openGame(create.Request, create.Genesis.Seed)
		if code != "" || storage.Pins(e.Pins()) != create.Genesis.Pins {
			return storage.ErrPinned
		}
		scratch.engine = e
		scratch.seats = create.Request.Config.Seats
		return nil
	}
	return storage.Recovery{
		CheckPins: func(p storage.Pins) error {
			f, ok := m.games[p.Game]
			expected := storage.Pins(f.Versions)
			expected.Config = p.Config
			if !ok || expected != p {
				return storage.ErrPinned
			}
			return nil
		},
		Restore: func(create, at storage.Record, payload []byte) error {
			if at.Step == nil || open(create) != nil {
				return storage.ErrPinned
			}
			return scratch.engine.Restore(payload, exec.Step(*at.Step))
		},
		Replay: func(rec storage.Record) error {
			if rec.Genesis != nil && open(rec) != nil {
				return storage.ErrPinned
			}
			if scratch.engine == nil || rec.Step == nil {
				return storage.ErrPinned
			}
			return scratch.engine.Replay(rec.Request, rec.Result, (*exec.Step)(rec.Step))
		},
	}
}

func (m *match) recover() string {
	if m.log != nil || m.fault != "" {
		return m.fault
	}
	var scratch frontier
	log, err := m.openJournal(&scratch)
	if err != nil {
		m.fault = "STORE_FAULT"
		if errors.Is(err, storage.ErrPinned) {
			m.fault = "RULES_PINNED"
		}
		return m.fault
	}
	m.log, m.frontier = log, scratch
	return ""
}
