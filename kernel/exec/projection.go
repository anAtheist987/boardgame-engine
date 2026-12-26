package exec

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"strconv"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

// Only these typed values enter a result. All position data is derived at
// emission time, before transport hints, policy or receipt numbering.
type projection struct {
	Data wire.ViewData
	Now  wire.Now
	// Private, immutable canon-v1 bytes at the final controls revision.
	// Restore and tagged resampling leave this empty.
	encoded []byte
}

type observation struct {
	View             wire.View
	Where, WaitingOn []wire.ID
	Amend            bool
}

type catalog func(namespace, kind string, fields wire.Fields) bool

// A Provider may reuse backing storage on its next call. Freeze each
// observation before Decisions or another seat can touch it.
func freezeView(v wire.View) wire.View {
	require(len(v.Prompts) == 0, "provider view supplied kernel prompts")
	v.Prompts = nil
	v.Zones = slices.Clone(v.Zones)
	for i, z := range v.Zones {
		if z.Owner != nil {
			owner := *z.Owner
			v.Zones[i].Owner = &owner
		}
	}
	v.Entities = slices.Clone(v.Entities)
	for i, e := range v.Entities {
		if e.Owner != nil {
			owner := *e.Owner
			v.Entities[i].Owner = &owner
		}
		v.Entities[i].Facets = maps.Clone(e.Facets)
	}
	v.Tracks = slices.Clone(v.Tracks)
	v.Panels = slices.Clone(v.Panels)
	for i, p := range v.Panels {
		v.Panels[i].Props = maps.Clone(p.Props)
	}
	return v
}

func (allowed catalog) accepts(ns, kind string, fields wire.Fields) bool {
	if !wire.ValidFields(fields) {
		return false
	}
	input := maps.Clone(fields)
	ok := allowed(ns, kind, input)
	if !maps.Equal(fields, input) {
		panic(cause{callback{method: "Allow"}, "Allow mutated field input"})
	}
	return ok
}

func validEvent(e wire.VisibleEvent, allowed catalog) bool {
	return (e.Source == "engine" || e.Source == "referee") && wire.ValidID(e.Kind) &&
		kernel.ValidRefs(e.RuleRef) && allowed.accepts("event", e.Kind, e.Fields)
}

func validView(v wire.View, seats []wire.ID, allowed catalog) bool {
	ownerOK := func(id *string) bool { return id == nil || slices.Contains(seats, *id) }
	// Zones are roots. A visible container may point to another container.
	parent := make(map[string]string, len(v.Zones)+len(v.Entities))
	for _, z := range v.Zones {
		if _, dup := parent[z.ID]; dup || !wire.ValidID(z.ID) || !wire.ValidID(z.Kind) || !ownerOK(z.Owner) {
			return false
		}
		parent[z.ID] = ""
	}
	for _, e := range v.Entities {
		if _, dup := parent[e.ID]; dup || !wire.ValidID(e.ID) || !wire.ValidID(e.Kind) || !ownerOK(e.Owner) ||
			e.At == "" || !allowed.accepts("entity", e.Kind, e.Facets) {
			return false
		}
		parent[e.ID] = e.At
	}
	for _, e := range v.Entities {
		at := e.At
		for hops := 0; at != ""; hops++ {
			next, ok := parent[at]
			if !ok || hops > len(v.Entities) {
				return false
			}
			at = next
		}
	}
	seen := make(map[string]bool, len(v.Tracks))
	for _, t := range v.Tracks {
		if seen[t.ID] || !wire.ValidID(t.ID) || t.Min < -wire.MaxInt || t.Max > wire.MaxInt ||
			t.Min > t.Value || t.Value > t.Max {
			return false
		}
		seen[t.ID] = true
	}
	seen = make(map[string]bool, len(v.Panels))
	for _, p := range v.Panels {
		if seen[p.ID] || !wire.ValidID(p.ID) || !wire.ValidID(p.Widget) ||
			!allowed.accepts("panel", p.Widget, p.Props) {
			return false
		}
		seen[p.ID] = true
	}
	return true
}

func project(o observation, b Issuer, seats []wire.ID, privacy string, terminal, undo bool, allowed catalog) (projection, error) {
	if len(o.View.Prompts) != 0 || !validView(o.View, seats, allowed) || !kernel.UniqueIDs(o.WaitingOn) ||
		(privacy != "certified" && privacy != "uncertified") {
		return projection{}, errors.New("invalid view")
	}
	for _, s := range o.WaitingOn {
		if !slices.Contains(seats, s) {
			return projection{}, errors.New("invalid audience")
		}
	}
	for _, id := range o.Where {
		if !wire.ValidID(id) || id == "terminal" && (!terminal || len(o.Where) != 1) {
			return projection{}, errors.New("invalid path")
		}
	}
	if terminal {
		o.Where = []string{"terminal"}
		o.WaitingOn = nil
	}
	p := projection{Data: wire.ViewData{View: o.View, Privacy: privacy}, Now: wire.Now{Where: o.Where, WaitingOn: o.WaitingOn}}
	for _, d := range b.Open {
		p.Data.View.Prompts = append(p.Data.View.Prompts, d.Prompt)
		p.Now.Yours = append(p.Now.Yours, d.Prompt.ID)
	}
	if undo {
		p.Data.Controls = append(p.Data.Controls, wire.Control{Kind: "undo"})
	}
	if o.Amend {
		p.Data.Controls = append(p.Data.Controls, wire.Control{Kind: "amend"})
	}
	return p, nil
}

func (p *projection) controls(rev int64) {
	p.encoded = nil
	for i, c := range p.Data.Controls {
		p.Data.Controls[i].Basis = "ctl." + c.Kind + "@" + strconv.FormatInt(rev, 10)
	}
}

func notice(kind string) wire.VisibleEvent {
	return wire.VisibleEvent{Kind: kind, Source: "engine", RuleRef: wire.Refs{"BGE:wire#control"}, Fields: wire.Fields{}}
}

// Compare controls at the previous visible revision, so rebasing cannot
// itself cause a row. Transport events never appear in semantic previews.
func (p *projection) batch(old projection, rev int64, writer bool, events []wire.VisibleEvent) ([]wire.VisibleEvent, error) {
	var err error
	compared := false
	switch {
	case rev == 0:
		events = append([]wire.VisibleEvent{notice("created")}, events...)
	case len(events) == 0:
		p.controls(rev)
		if old.encoded == nil {
			old.encoded, err = wire.Canonical(old)
			if err != nil {
				return nil, err
			}
		}
		p.encoded, err = wire.Canonical(*p)
		if err != nil {
			return nil, err
		}
		compared = true
		if !bytes.Equal(old.encoded, p.encoded) {
			events = []wire.VisibleEvent{notice("changed")}
		} else if writer {
			events = []wire.VisibleEvent{notice("ack")}
		}
	}
	// Without controls there is no revision-dependent field to update.
	if len(events) > 0 && (!compared || len(p.Data.Controls) != 0) {
		p.controls(rev + 1)
		p.encoded, err = wire.Canonical(*p)
	}
	return events, err
}

// Match wire.Canonical(views) using the just-validated seat encodings.
// Appending copies the bytes so a caller can never mutate a cached view.
func encodeViews(views map[string]projection) []byte {
	seats := slices.Sorted(maps.Keys(views))
	size := 2
	for _, seat := range seats {
		size += len(seat) + 4 + len(views[seat].encoded)
	}
	out := make([]byte, 1, size)
	out[0] = '{'
	for i, seat := range seats {
		if i != 0 {
			out = append(out, ',')
		}
		out = append(out, canonical(seat)...)
		out = append(out, ':')
		require(len(views[seat].encoded) > 0, "missing frozen projection")
		out = append(out, views[seat].encoded...)
	}
	return append(out, '}')
}
