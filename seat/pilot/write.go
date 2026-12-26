package pilot

import (
	"time"

	client "bge.invalid/engine/seat"
	"bge.invalid/engine/wire"
)

// Pending retains one unresolved intention in memory. Never print or persist
// it. Request returns a detached copy for recovery on the same binding only.
type Pending struct{ packet []byte }

func (p Pending) Request() wire.Request {
	req, _ := wire.DecodeRequest(p.packet) // validated before preview
	return req
}

func (s *seat) write(a *attempt) (*wire.CommitReceipt, *Pending, Wake) {
	p := &Pending{packet: a.packet}
	for retry := false; ; retry = true {
		if s.ctx.Err() != nil {
			if retry {
				return nil, p, Wake{Reason: "uncertain", Code: "OUTCOME_UNKNOWN"}
			}
			return nil, nil, Wake{Reason: "cancelled"}
		}
		req := p.Request()
		r := s.call(s.ctx, req)
		// Treat an inconsistent reply exactly like a lost reply. A fresh
		// intention must advance the visible revision even on replay.
		if !client.Matches(req, r) || r.OK && r.Rev <= a.Rev {
			r = wire.Failure("OUTCOME_UNKNOWN")
		}
		s.floor = max(s.floor, r.Rev)
		if r.OK {
			return r.Receipt, nil, Wake{Reason: "confirmed"}
		}
		w := rejection(r)
		if w.Code == "OUTCOME_UNKNOWN" && !retry && s.ctx.Err() == nil {
			s.emit(*a, w)
			a.TS = time.Now()
			a.Retry = true
			continue
		}
		// An auth denial can hide a durable result. A failed recovery
		// connection also says nothing about the first write.
		if w.Code == "OUTCOME_UNKNOWN" || retry && (w.Reason == "takeover" || r.ExitCode() == wire.ExitInternal) {
			return nil, p, Wake{Reason: "uncertain", Code: w.Code}
		}
		return nil, nil, w
	}
}
