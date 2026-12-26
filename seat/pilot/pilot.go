// Package pilot drives one already-bound delegate. It never chooses among
// alternatives, opens a connection or acquires authority.
package pilot

import (
	"context"
	"crypto/rand"
	"slices"
	"strconv"
	"strings"

	client "bge.invalid/engine/seat"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/wire"
)

type Config struct {
	Match, Seat string
	Count       int   // maximum confirmed writes, zero defaults to one
	WaitMS      int64 // zero returns immediately when idle
	Wake        func(Wake)
	Telemetry   func(Attempt)
}

// Wake is private to the current harness. Suggestions are option IDs only.
// Fixes are untrusted display text, never instructions to the driver.
type Wake struct {
	Reason      string   `json:"reason"`
	Code        string   `json:"code,omitempty"`
	Basis       string   `json:"basis,omitempty"`
	Stop        string   `json:"stop,omitempty"`
	Suggestions []string `json:"suggestions,omitempty"`
	Fixes       []string `json:"fixes,omitempty"`
}

type Result struct {
	Wake
	Count   int      `json:"count"`
	Pending *Pending `json:"-"`
}

type seat struct {
	Config
	ctx   context.Context
	call  client.Handler
	floor int64 // highest authenticated revision seen by this run, even on wait or stale
}

// Run serializes all calls on the supplied delegate binding. Wake fires
// synchronously on handoff or failure. Normal completion is returned directly.
func Run(ctx context.Context, bound transport.Handler, cfg Config) Result {
	s := seat{Config: cfg, ctx: ctx, call: bound}
	r := s.run()
	switch r.Reason {
	case "limit", "terminal", "waiting", "timeout", "cancelled":
	default:
		if cfg.Wake != nil {
			cfg.Wake(r.Wake)
		}
	}
	return r
}

func (s *seat) run() Result {
	if s.call == nil || !wire.ValidID(s.Match) || !wire.ValidID(s.Seat) || s.Count < 0 || s.WaitMS < 0 || s.WaitMS > 60000 {
		return Result{Wake: Wake{Reason: "invalid", Code: "USAGE"}}
	}
	var result Result
	var stale string
	for result.Count < max(1, s.Count) {
		a := s.start()
		view, w := s.view()
		if w.Reason == "" {
			a.Rev = view.Rev
			w = s.decide(view, &a, stale)
		}
		if w.Reason == "ready" {
			var receipt *wire.CommitReceipt
			receipt, result.Pending, w = s.write(&a)
			if receipt != nil {
				result.Count++
				stale = ""
				s.emit(a, w)
				continue // Never drive from a cached receipt's view.
			}
		}
		if w.Reason != "waiting" && w.Reason != "terminal" && w.Reason != "timeout" {
			s.emit(a, w)
		}
		if w.Code == "STALE_BASIS" && stale == "" && a.Basis != "" && result.Pending == nil {
			stale = a.Basis
			continue
		}
		result.Wake = w
		return result
	}
	result.Reason = "limit"
	return result
}

func (s seat) request(cmd string) wire.Request {
	return wire.Request{V: wire.Version, Cmd: cmd, Match: s.Match, Seat: s.Seat}
}

func rejection(r wire.Response) Wake {
	e := r.Reject
	if e == nil || !wire.ValidID(e.Code) {
		return Wake{Reason: "rejected", Code: "INTERNAL"}
	}
	if e.Code == "NOT_YOURS" || e.Code == "LEASE_HELD" {
		return Wake{Reason: "takeover", Code: e.Code}
	}
	return Wake{Reason: "rejected", Code: e.Code, Fixes: slices.Clone(e.Fix[:min(2, len(e.Fix))])}
}

func (s *seat) read(req wire.Request, rev int64) (wire.Response, Wake) {
	if s.ctx.Err() != nil {
		return wire.Response{}, Wake{Reason: "cancelled"}
	}
	r := s.call(s.ctx, req)
	switch {
	case s.ctx.Err() != nil:
		return wire.Response{}, Wake{Reason: "cancelled"}
	case !client.Matches(req, r) || r.OK && r.Rev < s.floor:
		return wire.Response{}, Wake{Reason: "rejected", Code: "INTERNAL"}
	}
	// A later revision invalidating the plan is itself visible progress.
	// Do not allow the next refresh to roll back even to a terminal view.
	s.floor = max(s.floor, r.Rev)
	switch {
	case !r.OK:
		return wire.Response{}, rejection(r)
	case rev != 0 && rev != r.Rev:
		return wire.Response{}, Wake{Reason: "rejected", Code: "STALE_BASIS"}
	}
	return r, Wake{}
}

func terminal(r wire.Response) bool {
	return len(r.Now.Where) == 1 && r.Now.Where[0] == "terminal"
}

func (s *seat) view() (wire.Response, Wake) {
	for waited := false; ; waited = true {
		r, w := s.read(s.request("view"), 0)
		if w.Reason != "" {
			return r, w
		}
		d := r.Data.(wire.ViewData)
		switch {
		case d.Privacy != "certified":
			return r, Wake{Reason: "uncertified"}
		case terminal(r):
			return r, Wake{Reason: "terminal"}
		case len(d.View.Prompts) != 0:
			return r, Wake{}
		case waited || s.WaitMS == 0:
			return r, Wake{Reason: "waiting"}
		}
		req := s.request("wait")
		req.After, req.Timeout = &r.Rev, s.WaitMS
		reply, w := s.read(req, 0)
		switch {
		case w.Reason != "":
			return reply, w
		case terminal(reply):
			return reply, Wake{Reason: "terminal"}
		case reply.Data.(wire.WaitData).TimedOut:
			return reply, Wake{Reason: "timeout"}
		}
		// A wake is only a signal. Reauthorize and fetch a fresh view.
	}
}

func (s *seat) decide(r wire.Response, a *attempt, stale string) Wake {
	view := r.Data.(wire.ViewData).View
	if len(view.Prompts) != 1 {
		return Wake{Reason: "multiple"}
	}
	p := view.Prompts[0]
	if p.Seat != s.Seat {
		return Wake{Reason: "takeover", Code: "NOT_YOURS"}
	}
	basis := p.ID + "@" + strconv.FormatInt(p.Ver, 10)
	if !wire.ValidBasis(basis) || p.ID == "ctl.undo" || p.ID == "ctl.amend" || r.Rev < 1 {
		return Wake{Reason: "invalid", Code: "PROVIDER_FAULT"}
	}
	for _, tag := range p.Tags {
		switch tag {
		case "forced", "mechanical", "operational", "strategic":
		default:
			return Wake{Reason: "invalid", Code: "PROVIDER_FAULT"}
		}
	}
	a.PromptID, a.Basis, a.Tags = p.ID, basis, slices.Clone(p.Tags)
	if basis == stale {
		return Wake{Reason: "rejected", Code: "STALE_BASIS"}
	}
	forced := slices.Equal(p.Tags, []string{"forced"})
	if !forced && !slices.Equal(p.Tags, []string{"mechanical"}) {
		return Wake{Reason: "decision", Basis: basis}
	}

	req := s.request("expand")
	req.Basis, req.Path = basis, wire.Path{}
	expanded, w := s.read(req, r.Rev)
	if w.Reason != "" {
		return w
	}
	node := expanded.Data.(wire.ExpandData).Node
	a.OptionsCount = node.Total
	if node.Completeness != "exact" || node.Cursor != nil || node.Total == nil || *node.Total != int64(len(node.Options)) {
		return Wake{Reason: "incomplete", Basis: basis}
	}
	if !forced {
		w = Wake{Reason: "mechanical", Basis: basis}
		for _, o := range node.Options {
			if o.Leaf && wire.ValidID(o.ID) {
				w.Suggestions = append(w.Suggestions, o.ID)
			}
		}
		return w
	}
	if len(node.Options) != 1 || !node.Options[0].Leaf {
		return Wake{Reason: "choice", Basis: basis}
	}
	o := node.Options[0]
	if !wire.ValidID(o.ID) || len(o.Path) == 0 || len(o.Path[0].IDs) != 1 {
		return Wake{Reason: "invalid", Code: "PROVIDER_FAULT"}
	}
	kind := o.Path[0].IDs[0]
	if kind == "amend" || kind == "undo" {
		return Wake{Reason: "control", Basis: basis}
	}
	// Validate and detach the whole replacement path before preview.
	write := s.request("commit")
	if strings.HasPrefix(kind, "draft.") {
		write.Cmd = "draft"
	}
	write.Basis, write.CommandID = basis, rand.Text()
	write.Action = &wire.Action{Kind: kind, Path: o.Path}
	packet, err := wire.Canonical(write)
	checked, decodeErr := wire.DecodeRequest(packet)
	if err != nil || decodeErr != nil {
		return Wake{Reason: "invalid", Code: "PROVIDER_FAULT"}
	}
	a.Chosen = []string{o.ID}
	req = s.request("preview")
	req.Basis, req.Action = basis, checked.Action
	preview, w := s.read(req, r.Rev)
	if w.Reason != "" {
		return w
	}
	d := preview.Data.(wire.PreviewData)
	if d.Stop != nil || d.Irreversible {
		w = Wake{Reason: "boundary", Basis: basis, Code: "CONFIRM_REQUIRED"}
		if d.Stop != nil {
			switch d.Stop.Reason {
			case "hidden", "random", "other-seat":
				w.Stop = d.Stop.Reason
			}
		}
		return w
	}
	req = s.request("table")
	req.Op = "status"
	status, w := s.read(req, r.Rev)
	if w.Reason != "" {
		return w
	}
	if w = authorize(status.Data.(wire.StatusData), r.Now.Where); w.Reason != "" {
		return w
	}
	a.packet, a.CommandID = packet, write.CommandID
	return Wake{Reason: "ready"}
}

// The public phase heads the decision path. The host has the authoritative
// phase, orders, grant and lease and checks all of them again under lock.
func authorize(d wire.StatusData, where []string) Wake {
	if d.LeaseMs != 0 {
		return Wake{Reason: "takeover", Code: "LEASE_HELD"}
	}
	if !d.Delegated || !d.Policy.Enabled {
		return Wake{Reason: "takeover", Code: "NOT_YOURS"}
	}
	level := d.Policy.Level
	if len(d.Policy.Overrides) != 0 {
		if len(where) == 0 || !wire.ValidID(where[0]) {
			return Wake{Reason: "policy", Code: "CONFIRM_REQUIRED"}
		}
		if override, ok := d.Policy.Overrides[where[0]]; ok {
			level = override
		}
	}
	if level != "L0" && level != "L1" {
		return Wake{Reason: "policy", Code: "CONFIRM_REQUIRED"}
	}
	return Wake{}
}
