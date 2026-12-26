package host

import (
	"context"
	"time"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/table"
)

// SetCopilotWrites is an operator setting. Every new server starts read-only
// for copilot play. Ordinary handlers and human activity are unaffected.
func (s *Server) SetCopilotWrites(enabled bool) { s.copilotWrites.Store(enabled) }
func (s *Server) CopilotWrites() bool           { return s.copilotWrites.Load() }

// Readback is private to the trusted principal client. Key is the acknowledged
// key activity ID. The digests cover policy, preview and the full seat projection.
type Readback struct {
	Proposal, Key, Policy, Preview, View string
	Rev                                  int64
	Expires                              time.Time
	Source                               table.CostSource
	Cost                                 table.Cost
	Game, Price                          string
	Reader                               table.PriceReader
	Terms                                table.TermsReader
	Unknown                              string
}

// Approval copies share one spend. No approval or guard field is serializable.
type Approval struct{ seal *seal }

type seal struct {
	Readback
	owner, advice *table.Grant
	packet        string
	spend         func() bool
	now           func() time.Time
}

// Approve freezes the exact packet from the detached offer at the private key.
// The person never supplies a replacement action, selector or command ID.
func Approve(owner, advice *table.Grant, d Readback, packet wire.Request) *Approval {
	if owner == nil || owner.Binding().Role != table.Principal || advice == nil || !advice.AdviceOnly() ||
		d.Proposal == "" || d.Key == "" || d.Policy == "" || d.Preview == "" || d.Rev < 1 ||
		d.Expires.IsZero() {
		return nil
	}
	if d.Terms == nil && d.Unknown != "" || d.Reader != nil && d.Terms != nil {
		return nil
	}
	if d.Reader != nil || d.Terms != nil {
		if d.Game == "" || d.Price == "" || d.Source != (table.CostSource{}) || d.Cost != (table.Cost{}) {
			return nil
		}
	} else if !d.Cost.Known || !d.Source.Valid() || d.Game != "" || d.Price != "" {
		return nil
	}
	digest, err := wire.Digest(packet)
	if err != nil {
		return nil
	}
	projected := advice.AdviceView()
	if projected == "" || d.View != "" && d.View != projected {
		return nil
	}
	d.View = projected
	spend := advice.BindKey(owner, d.Key, d.Proposal, digest)
	if spend == nil {
		return nil
	}
	return &Approval{&seal{Readback: d, owner: owner, advice: advice, packet: digest, now: time.Now, spend: spend}}
}

// Submit is the sole restricted route. A retry can only find the identical
// durable result under current principal authority. The second result is a
// private reason for a fresh read-back, never a new protocol code.
func (s *Server) Submit(ctx context.Context, owner *table.Grant, a *Approval, id string, r wire.Request) (wire.Response, string) {
	if a == nil || a.seal == nil || a.seal.spend == nil {
		return wire.Failure("CONFIRM_REQUIRED"), "NO_APPROVAL"
	}
	k := a.seal
	// Spend before every early exit, even a malformed or cancelled call.
	// Exact retries still go through authorized journal lookup.
	fresh := k.spend()
	if !s.enter() {
		return wire.Failure("NOT_YOURS"), "RETIRED"
	}
	defer s.active.Done()
	packet, err := wire.Canonical(r)
	if err != nil {
		return wire.Failure("USAGE"), "ACTION_CHANGED"
	}
	q, err := wire.DecodeRequest(packet)
	if err != nil || q.Cmd != "commit" && q.Cmd != "draft" || owner != k.owner ||
		id != k.Proposal || !k.matches(q) {
		return wire.Failure("CONFIRM_REQUIRED"), "ACTION_CHANGED"
	}
	guard := &attempt{seal: k, server: s, ctx: ctx, fresh: fresh}
	out := s.slot(owner.Binding().Match).run(ctx, s, owner, q, guard)
	return out, guard.reason
}

type attempt struct {
	*seal
	server                *Server
	ctx                   context.Context
	fresh, checked        bool
	view                  wire.View
	menu                  wire.ActionNode
	reason                string
	stopped, irreversible bool
}

func (k *seal) matches(r wire.Request) bool {
	digest, err := wire.Digest(r)
	return err == nil && digest == k.packet
}

func (a *attempt) refuse(reason string) string {
	a.reason = reason
	return "CONFIRM_REQUIRED"
}

func (a *attempt) authority(m *match, owner *table.Grant, r wire.Request, p *wire.PreviewData) string {
	if !a.fresh {
		return a.refuse("SPENT")
	}
	if a.ctx.Err() != nil {
		return a.refuse("CANCELLED")
	}
	if !a.server.CopilotWrites() {
		return a.refuse("READ_ONLY")
	}
	if owner != a.owner || !a.matches(r) {
		return a.refuse("ACTION_CHANGED")
	}
	if code := m.table.CheckAdviceLocked(owner, a.advice, a.Key, a.Policy, r, p); code != "" {
		return code
	}
	if !a.now().Before(a.Expires) {
		return a.refuse("EXPIRED")
	}
	return ""
}

func (a *attempt) begin(m *match, owner *table.Grant, r wire.Request) string {
	if code := a.authority(m, owner, r, nil); code != "" {
		return code
	}
	v := m.view(r.Seat)
	data, ok := v.Data.(wire.ViewData)
	if !v.OK || !ok || v.Rev != a.Rev {
		return a.refuse("POSITION_CHANGED")
	}
	if hash, err := wire.Digest(data); err != nil || hash != a.View {
		return a.refuse("POSITION_CHANGED")
	}
	a.view = data.View
	if a.Terms != nil {
		menu := m.read(wire.Request{V: 1, Cmd: "expand", Match: r.Match, Seat: r.Seat, Basis: r.Basis, Path: wire.Path{}})
		options, ok := menu.Data.(wire.ExpandData)
		if !menu.OK || !ok || menu.Rev != v.Rev {
			return a.refuse("POSITION_CHANGED")
		}
		a.menu = options.Node
	}
	return ""
}

// Called with the kernel's checked, projected prefix before settlement.
func (a *attempt) check(m *match, owner *table.Grant, r wire.Request, p wire.PreviewData) string {
	if a.checked {
		return a.refuse("PREVIEW_CHANGED")
	}
	if code := a.authority(m, owner, r, &p); code != "" {
		return code
	}
	if a.Terms != nil {
		pins := m.engine.Pins()
		if pins.Game != a.Game || !pins.Matches(a.advice.AdvicePins()) {
			return a.refuse("COST_CHANGED")
		}
		price, unknown, _ := a.Terms.Quote(pins, r.Seat, a.view, a.menu, *r.Action, p)
		if price == "" || price != a.Price || unknown != a.Unknown {
			return a.refuse("COST_CHANGED")
		}
	} else if a.Reader != nil {
		if m.engine.Pins().Game != a.Game || a.Reader.Quote(r.Seat, a.view, *r.Action, p) != a.Price {
			return a.refuse("COST_CHANGED")
		}
	} else if cost := a.Source.Project(a.view, p); !cost.Known || cost != a.Cost {
		return a.refuse("COST_CHANGED")
	}
	if digest, err := wire.Digest(p); err != nil || digest != a.Preview {
		return a.refuse("PREVIEW_CHANGED")
	}
	// A scalar can describe the prefix but cannot certify the boundary.
	if p.Stop != nil && a.Terms == nil {
		return a.refuse("TERMS_REQUIRED")
	}
	a.stopped, a.irreversible = p.Stop != nil, p.Irreversible
	a.checked = true
	return ""
}

func (a *attempt) finish(m *match, owner *table.Grant, r wire.Request) string {
	if !a.checked || a.reason != "" {
		return a.refuse("UNCHECKED")
	}
	return a.authority(m, owner, r, nil)
}
