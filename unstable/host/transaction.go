package host

import (
	"errors"
	"strconv"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/storage"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
)

// A detached engine becomes visible only on successful sync and publication.
func (m *match) openGame(r wire.Request, seed [32]byte) (exec.Engine, string) {
	f, ok := m.games[r.Game]
	if !ok {
		return nil, "UNSUPPORTED"
	}
	if r.Config == nil {
		return nil, "USAGE"
	}
	e, err := f.Open(m.id, *r.Config, seed)
	if err != nil || e == nil {
		return nil, "PROVIDER_FAULT"
	}
	pins := f.Versions
	pins.Config, err = wire.Digest(r.Config)
	if err != nil || e.Pins() != pins {
		return nil, "RULES_PINNED"
	}
	return e, ""
}

// read cannot publish or carry any private Step fields into an envelope.
func (m *match) read(r wire.Request) wire.Response {
	out := m.engine.Prepare(r, nil)
	if out.Durable || out.Step != nil || out.Publish != nil || !transport.Matches(r, out.Result) {
		return wire.Failure("PROVIDER_FAULT")
	}
	return out.Result
}

func (m *match) view(seat string) wire.Response {
	return m.read(wire.Request{V: 1, Cmd: "view", Match: m.id, Seat: seat})
}

func (m *match) decision(r wire.Request) table.Decision {
	var d table.Decision
	if r.Cmd == "new" {
		return d
	}
	view := m.view(r.Seat)
	if len(view.Now.Where) > 0 {
		d.Phase = view.Now.Where[0]
	}
	if data, ok := view.Data.(wire.ViewData); ok {
		for _, p := range data.View.Prompts {
			if p.ID+"@"+strconv.FormatInt(p.Ver, 10) == r.Basis {
				d.Tags = p.Tags
				break
			}
		}
	}
	return d
}

func (m *match) write(s *Server, g *table.Grant, r wire.Request, guard *attempt) (reply wire.Response) {
	prior, found, err := m.log.Lookup(r)
	if errors.Is(err, storage.ErrIDReuse) {
		return wire.Failure("ID_REUSE")
	}
	if err != nil {
		return wire.Failure("STORE_FAULT")
	}
	if found {
		if !prior.Replayed || !transport.Matches(r, prior) {
			return wire.Failure("STORE_FAULT")
		}
		if code := m.authorize(g, r); code != "" {
			return wire.Failure(code)
		}
		return prior
	}
	var appending bool
	if guard != nil {
		defer m.table.SpendKeyLocked(g, guard.Key)
		if code := guard.begin(m, g, r); code != "" {
			return wire.Failure(code)
		}
		slot, code := m.stageConfirmation(r)
		if code != "" {
			guard.reason = code
			return wire.Failure("CONFIRM_REQUIRED")
		}
		// A process exit during Prepare leaves a lookup-only record. A
		// rejected candidate on the running host releases it immediately.
		defer func() {
			if !appending && slot.SaveSync([]byte("null")) != nil {
				reply = wire.Failure("STORE_FAULT")
			}
		}()
	}
	e := m.engine
	var seed [32]byte
	if r.Cmd == "new" {
		if e != nil {
			return wire.Failure("EXISTS")
		}
		seed = s.seed()
		var code string
		e, code = m.openGame(r, seed)
		if code != "" {
			return wire.Failure(code)
		}
	} else if e == nil {
		return wire.Failure("NOT_YOURS")
	}

	if code := e.Check(r); code != "" {
		// K may supply the authorized position and a fresh view hint.
		rejected := e.Prepare(r, nil)
		if !rejected.Durable && rejected.Result.Reject != nil && rejected.Result.Reject.Code == code {
			return rejected.Result
		}
		return wire.Failure(code)
	}
	// Only principal and delegate have private seat projections in K v0.
	// The delegate's checked preview is evaluated before settlement. Recheck
	// admission at the durable boundary for expiry during a long preparation.
	var decision table.Decision
	var confirm func(wire.PreviewData) string
	if guard != nil {
		confirm = func(p wire.PreviewData) string { return guard.check(m, g, r, p) }
	} else if g.Binding().Role == table.Delegate {
		decision = m.decision(r)
		confirm = func(p wire.PreviewData) string {
			decision.Preview = &p
			return m.table.AdmitLocked(g, r, decision)
		}
	}
	out := e.Prepare(r, confirm)
	if !transport.Matches(r, out.Result) || out.Result.Replayed {
		return wire.Failure("PROVIDER_FAULT")
	}
	if !out.Durable {
		if out.Result.OK {
			return wire.Failure("PROVIDER_FAULT")
		}
		return out.Result
	}
	rec := storage.Record{Request: r, Result: out.Result}
	if out.Result.OK {
		if out.Step == nil || out.Publish == nil {
			return wire.Failure("PROVIDER_FAULT")
		}
		// The conversion enforces exact structural agreement, including Facts.
		rec.Step = (*storage.Step)(out.Step)
		if r.Cmd == "new" {
			rec.Genesis = &storage.Genesis{Pins: storage.Pins(e.Pins()), Seed: seed}
		}
	} else if out.Result.ExitCode() != wire.ExitRejected || out.Step != nil || out.Publish != nil {
		return wire.Failure("PROVIDER_FAULT")
	}
	if code := m.table.AdmitLocked(g, r, decision); code != "" {
		return wire.Failure(code)
	}
	if guard != nil {
		if out.Result.OK && guard.checked && !guard.settled(m, r, out) {
			s.settlementDefects.Add(1)
			return wire.Failure(guard.refuse("SETTLEMENT_MISMATCH"))
		}
		if code := guard.finish(m, g, r); code != "" {
			return wire.Failure(code)
		}
		appending = true
	}
	if err := m.log.Append(rec); err != nil {
		switch {
		case errors.Is(err, storage.ErrPinned):
			return wire.Failure("RULES_PINNED")
		case errors.Is(err, storage.ErrInvalid):
			return wire.Failure("PROVIDER_FAULT")
		case errors.Is(err, storage.ErrIDReuse):
			return wire.Failure("ID_REUSE")
		case errors.Is(err, storage.ErrStore):
			m.suspend()
			return wire.Failure("STORE_FAULT")
		default:
			m.suspend()
			return wire.Failure("OUTCOME_UNKNOWN")
		}
	}
	if out.Result.OK {
		if out.Publish() != nil {
			m.suspend()
			return wire.Failure("OUTCOME_UNKNOWN")
		}
		if rec.Genesis != nil {
			m.engine = e
			m.seats = r.Config.Seats
		}
		m.notify()
		if m.hooks.due(rec.Step.Seq) {
			// Optional restore cache. Losing it cannot undo a synced write.
			_ = m.checkpoint()
		}
	}
	return out.Result
}

func (m *match) checkpoint() error {
	if m.suspended || m.engine == nil || m.log == nil || !m.hooks.canCheckpoint() {
		return ErrStore
	}
	image, err := m.engine.Checkpoint()
	if err != nil || len(image) == 0 || m.log.Checkpoint(image) != nil {
		return ErrStore
	}
	return nil
}
