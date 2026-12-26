package turn

import (
	"slices"
	"time"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

// Prepare the immutable prefix before parking. Each log page is checked
// at the same visible revision. Never advance the display cursor on error.
func (s *Session) catchUp(rev int64) string {
	if n := len(s.log); n > 0 && s.log[n-1].Rev == rev {
		return ""
	}
	for {
		after := int64(len(s.log))
		q := s.request("log")
		q.After, q.Limit = &after, 200
		r, code := s.read(q, rev)
		if code != "" {
			return code
		}
		d := r.Data.(wire.LogData)
		for _, e := range d.Events {
			if e.EventID != int64(len(s.log))+1 || e.Rev > rev || e.Rev < 1 {
				return "PROVIDER_FAULT"
			}
			e.Event = kernel.CloneEvent(e.Event)
			s.log = append(s.log, e)
		}
		if len(d.Events) < 200 {
			return ""
		}
	}
}

func (s *Session) next(out *reply) string {
	s.clear()
	deadline := time.Now().Add(time.Duration(s.cfg.WaitMS) * time.Millisecond)
	for {
		r, code := s.read(s.request("view"), 0)
		if code != "" {
			return code
		}
		d := r.Data.(wire.ViewData)
		for _, p := range d.View.Prompts {
			if p.Seat != s.cfg.Seat {
				return "NOT_YOURS"
			}
			if !wire.ValidBasis(basis(p)) || p.ID == "ctl.undo" || p.ID == "ctl.amend" {
				return "PROVIDER_FAULT"
			}
		}
		if r.Rev < 1 {
			return "PROVIDER_FAULT"
		}
		if code = s.catchUp(r.Rev); code != "" {
			if code == "STALE_BASIS" && time.Now().Before(deadline) {
				continue
			}
			return code
		}
		terminal := slices.Equal(r.Now.Where, []string{"terminal"})
		left := time.Until(deadline).Milliseconds()
		if !terminal && len(d.View.Prompts) == 0 && left > 0 {
			q := s.request("wait")
			q.After, q.Timeout = &r.Rev, left
			w, code := s.read(q, 0)
			if code != "" {
				return code
			}
			// Even a timeout can race an opening. Require an actual fresh view.
			if w.Data.(wire.WaitData).TimedOut {
				deadline = time.Time{}
			}
			continue
		}
		out.Rev, out.Privacy, out.Where = r.Rev, d.Privacy, r.Now.Where
		out.Changes = s.log[s.delivered:]
		switch {
		case terminal:
			out.Result = "terminal"
		case len(d.View.Prompts) == 0:
			out.Result = "waiting"
		default:
			s.menu = &menu{rev: r.Rev, view: d, where: r.Now.Where}
			for _, p := range d.View.Prompts {
				s.menu.streams = append(s.menu.streams, s.expand(p, r.Rev))
			}
			if code = s.page(out); code != "" {
				return code
			}
		}
		s.delivered = len(s.log)
		return ""
	}
}
