package turn

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"

	"bge.invalid/engine/seat"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/wire"
)

type Config struct {
	Match, Seat string
	WaitMS      int64
	OptionBytes int
}

// Session owns no grant. Its context must end with the binding.
type Session struct {
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	call    seat.Handler
	cfg     Config
	floor   int64
	retired string
	log     []wire.StreamEvent

	delivered int
	menu      *menu
	serial    int
	shown     int
	preview   []byte
	pending   *pending
}

type menu struct {
	rev   int64
	view  wire.ViewData
	where []string

	options []entry
	streams []*stream
}

type pending struct {
	n      int
	rev    int64
	packet []byte
}

type reply struct {
	Seat     string              `json:"seat"`
	Privacy  string              `json:"privacy,omitempty"`
	Result   string              `json:"result"`
	Where    []string            `json:"where,omitempty"`
	Prompts  []wire.Prompt       `json:"prompts,omitempty"`
	Options  []option            `json:"options,omitempty"`
	More     bool                `json:"more,omitempty"`
	N        int                 `json:"n,omitempty"`
	Preview  *wire.PreviewData   `json:"preview,omitempty"`
	Changes  []wire.StreamEvent  `json:"changes,omitempty"`
	Rev      int64               `json:"rev,omitempty"`
	Receipt  *wire.CommitReceipt `json:"receipt,omitempty"`
	Replayed bool                `json:"replayed,omitempty"`
	Bytes    int                 `json:"bytes"`
}

// New pins the handler for the lifetime of this seat.
func New(ctx context.Context, bound transport.Handler, c Config) (*Session, error) {
	if bound == nil || !wire.ValidID(c.Match) || !wire.ValidID(c.Seat) || c.WaitMS < 0 || c.WaitMS > 60000 || c.OptionBytes < 0 {
		return nil, errors.New("turn: invalid binding or limits")
	}
	if c.OptionBytes == 0 {
		c.OptionBytes = 4096
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Session{ctx: ctx, cancel: cancel, cfg: c, call: bound}
	context.AfterFunc(ctx, s.Close)
	return s, nil
}

func (s *Session) Close() {
	s.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retire("cancelled")
}

func (s *Session) clear() {
	if m := s.menu; m != nil {

		for _, st := range m.streams {
			st.stop()
		}
	}
	s.menu = nil
	s.shown = 0
	s.preview = nil
}

func (s *Session) retire(code string) {
	s.clear()
	s.log = nil

	if s.pending != nil {
		s.pending.packet = nil // keep only the unresolved disposition
	}
	s.delivered = 0
	if s.retired == "" {
		s.retired = code
	}
	s.cancel()
}

func (s *Session) invalidate(code string) {
	if code == "NOT_YOURS" || code == "LEASE_HELD" || code == "cancelled" {
		s.retire(code)
	} else {
		s.clear()
	}
}

func (s *Session) request(cmd string) wire.Request {
	return wire.Request{V: wire.Version, Cmd: cmd, Match: s.cfg.Match, Seat: s.cfg.Seat}
}

func (s *Session) read(q wire.Request, rev int64) (wire.Response, string) {
	if s.ctx.Err() != nil {
		return wire.Response{}, "cancelled"
	}
	r := s.call(s.ctx, q)
	if s.ctx.Err() != nil {
		return wire.Response{}, "cancelled"
	}
	if !seat.Matches(q, r) || r.OK && r.Rev < s.floor {
		return wire.Response{}, "INTERNAL"
	}
	s.floor = max(s.floor, r.Rev)
	if !r.OK {
		return r, r.Reject.Code
	}

	if rev != 0 && rev != r.Rev {
		return wire.Response{}, "STALE_BASIS"
	}
	return r, ""
}

func (s *Session) status(rev int64) (wire.Policy, string) {
	q := s.request("table")
	q.Op = "status"
	r, code := s.read(q, rev)
	if code != "" {
		return wire.Policy{}, code
	}
	d := r.Data.(wire.StatusData)
	if !d.Delegated || !d.Policy.Enabled {
		return wire.Policy{}, "NOT_YOURS"
	}
	if d.LeaseMs != 0 {
		return wire.Policy{}, "LEASE_HELD"
	}
	return d.Policy, ""
}

// Command consumes one line and returns exactly one private JSON line.
// The byte count includes itself and the final LF.
func (s *Session) Command(line string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out reply
	code := s.run(strings.Fields(line), &out)
	if code != "" {
		out = reply{Result: code, Receipt: out.Receipt, Replayed: out.Replayed}
		if code != "USAGE" && code != "SHOW_REQUIRED" {
			s.invalidate(code)
		}
	}
	if s.pending != nil {
		out.Result = "OUTCOME_UNKNOWN"
	}
	out.Seat = s.cfg.Seat
	for {
		data, _ := json.Marshal(out)
		if len(data)+1 == out.Bytes {
			return append(data, '\n')
		}
		out.Bytes = len(data) + 1
	}
}

func (s *Session) run(args []string, out *reply) string {
	if s.retired != "" {
		return s.retired
	}
	if s.ctx.Err() != nil {
		return "cancelled"
	}
	if len(args) == 0 {
		return "USAGE"
	}
	cmd := args[0]
	n := 0
	if cmd == "show" {
		s.shown = 0
		s.preview = nil
	}
	if cmd == "show" || cmd == "do" {
		if len(args) != 2 {
			return "USAGE"
		}
		n, _ = strconv.Atoi(args[1])
		if n < 1 || strconv.Itoa(n) != args[1] {
			return "USAGE"
		}
	} else if len(args) != 1 {
		return "USAGE"
	}
	if s.pending != nil {
		if cmd != "do" || n != s.pending.n {
			return "OUTCOME_UNKNOWN"
		}
		return s.write(out, true)
	}
	if cmd == "next" {
		return s.next(out)
	}
	if s.menu == nil {
		return "STALE_BASIS"
	}
	m := s.menu
	out.Privacy = m.view.Privacy
	out.Rev = m.rev
	switch cmd {
	case "more":
		s.shown = 0
		s.preview = nil
		if len(m.streams) == 0 {
			return "USAGE"
		}
		return s.page(out)
	case "show", "do":
		i := n - (s.serial - len(m.options)) - 1
		if i < 0 || i >= len(m.options) {
			return "SHOW_REQUIRED"
		}
		e := m.options[i]
		if cmd == "do" && s.shown != n {
			return "SHOW_REQUIRED"
		}
		if cmd == "show" {
			q := s.request("preview")
			q.Basis, q.Action = basis(e.prompt), &e.action
			packet, err := wire.Canonical(q)
			if err != nil {
				return "PROVIDER_FAULT"
			}
			q, err = wire.DecodeRequest(packet)
			if err != nil {
				return "PROVIDER_FAULT"
			}
			r, code := s.read(q, m.rev)
			if code != "" {
				return code
			}
			d := r.Data.(wire.PreviewData)
			s.shown = n
			s.preview = packet
			out.Result, out.N, out.Preview = "preview", n, &d
			return ""
		}
		q, err := wire.DecodeRequest(s.preview)
		if err != nil {
			return "SHOW_REQUIRED"
		}
		live, code := s.read(s.request("view"), m.rev)
		if code != "" {
			return code
		}
		if !slices.ContainsFunc(live.Data.(wire.ViewData).View.Prompts, func(p wire.Prompt) bool {
			return p.Seat == s.cfg.Seat && basis(p) == q.Basis
		}) {
			return "STALE_BASIS"
		}
		policy, code := s.status(m.rev)
		if code != "" {
			return code
		}
		if !allowed(policy, m.where, e.prompt) {
			return "CONFIRM_REQUIRED"
		}
		q.Cmd, q.CommandID = "commit", rand.Text()
		if strings.HasPrefix(q.Action.Kind, "draft.") {
			q.Cmd = "draft"
		}
		packet, err := wire.Canonical(q)
		if err != nil {
			return "INTERNAL"
		}
		if _, err = wire.DecodeRequest(packet); err != nil {
			return "PROVIDER_FAULT"
		}
		s.pending = &pending{n, m.rev, packet}
		s.clear()
		return s.write(out, false)
	}
	return "USAGE"
}

func allowed(p wire.Policy, where []string, prompt wire.Prompt) bool {
	level := p.Level
	if len(p.Overrides) > 0 {
		if len(where) == 0 {
			return false
		}
		if l, ok := p.Overrides[where[0]]; ok {
			level = l
		}
	}
	return level == "L0" || level == "L1" && len(prompt.Tags) > 0 && !slices.Contains(prompt.Tags, "strategic")
}

// A lost reply may already have advanced the view. Only host dedupe on
// the exact packet can reconcile it. Never re-preview or mint a second ID.
func (s *Session) write(out *reply, recovering bool) string {
	p := s.pending
	for attempt := 0; attempt < 2; attempt++ {
		if s.ctx.Err() != nil {
			return "cancelled"
		}
		q, _ := wire.DecodeRequest(p.packet)
		r := s.call(s.ctx, q)
		if !seat.Matches(q, r) || r.OK && r.Rev <= p.rev {
			r = wire.Failure("OUTCOME_UNKNOWN")
		}
		if r.OK {

			s.pending = nil
			out.Receipt, out.Replayed = r.Receipt, r.Replayed
			s.floor = max(s.floor, r.Rev)
			return s.next(out)
		}
		code := r.Reject.Code
		if code != "OUTCOME_UNKNOWN" {
			if !recovering && attempt == 0 {
				s.pending = nil
			}
			return code
		}
	}
	return "OUTCOME_UNKNOWN"
}
