package exec

import (
	"slices"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

// position contains only an authorized seat projection and its visible rank.
type position struct {
	match, seat string
	rev         int64
	projection
}

func (p position) terminal() bool { return slices.Equal(p.Now.Where, []string{"terminal"}) }

// All interpolated values are validated IDs or kernel bases, with no shell
// metacharacters. Keep the wire independent of the CLI package.
func (p position) guide(r wire.Response) wire.Response {
	r.Rev, r.Now = p.rev, p.Now
	args := " -m " + p.match + " -s " + p.seat
	view := "bge view" + args
	_, show := r.Data.(wire.ViewData)
	if r.Reject != nil {
		r.Links.View = view
		r.Reject.Fix = []string{view}
	}
	if !p.terminal() {
		next := view
		if show {
			r.Links.View = view
			if len(p.Data.View.Prompts) > 0 {
				next = "bge expand" + args + " --basis " + kernel.Basis(p.Data.View.Prompts[0])
			} else {
				next = "bge wait" + args + " --timeout 1000"
			}
		}
		r.Next = []string{next}
	}
	// Every o200k_base token consumes at least one byte. This conservative
	// bound needs no tokenizer in deterministic code and never cuts an ID.
	fits := func() bool {
		g := struct {
			Now   wire.Now   `json:"now"`
			Next  []string   `json:"next"`
			Links wire.Links `json:"links"`
		}{r.Now, r.Next, r.Links}
		b, err := wire.Canonical(g)
		return err == nil && len(b) <= 150
	}
	if fits() {
		return r
	}
	r.Links = wire.Links{}
	if fits() {
		return r
	}
	if !p.terminal() {
		r.Next = []string{view}
		if fits() {
			return r
		}
	}
	r.Next = nil
	if !fits() {
		r.Now = wire.Now{}
		r.Next = []string{view}
		if !fits() {
			r.Next = nil
		}
	}
	return r
}

func (p position) failure(code string) wire.Response {
	r := wire.Failure(code)
	if p.rev == 0 || r.ExitCode() == wire.ExitNotYours || r.ExitCode() == wire.ExitInternal || r.ExitCode() == wire.ExitUsage {
		return r
	}
	return p.guide(r)
}

func (p position) success(data wire.Data) wire.Response {
	return p.guide(wire.Response{V: wire.Version, OK: true, Data: data})
}

func (p position) written(id string, events []wire.StreamEvent, creation bool) wire.Response {
	var data wire.Data = wire.WriteData{View: p.Data.View, Events: events}
	if creation {
		data = p.Data
	}
	hash, err := wire.Digest(p.Data.View)
	if err != nil || len(events) == 0 {
		return wire.Failure("PROVIDER_FAULT")
	}
	r := p.success(data)
	r.Receipt = &wire.CommitReceipt{CommandID: id, Rev: p.rev, ViewHash: hash, Events: [2]int64{events[0].EventID, events[len(events)-1].EventID}}
	return r
}

// Round-trip the closed wire object before crossing the authority boundary.
// This rejects invalid scalar values and detaches all maps and slice storage.
func detached(r wire.Response) wire.Response {
	b, err := wire.Canonical(r)
	if err == nil {
		if out, err := wire.DecodeResponse(b); err == nil {
			return out
		}
	}
	return wire.Failure("PROVIDER_FAULT")
}
