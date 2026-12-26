package table

import (
	"slices"

	"bge.invalid/engine/kernel/wire"
)

// Catalog is the trusted allowlist of typed fields usable in orders.
// Source "slot" names action steps, other sources name visible events.
type Catalog map[Field]string

type Field struct {
	Kind, Source, Field wire.ID
}

// Wire decoding has already checked level, overrides, operators and values.
// Reject catalog mistakes during configuration, before retiring any grant.
func (c Catalog) accepts(p wire.Policy) bool {
	for _, o := range p.Orders {
		typ := c[Field{o.Kind, o.Source, o.Field}]
		switch o.Op {
		case "excludes":
			if typ != "ids" || o.Source != "slot" {
				return false
			}
		case "le", "ge":
			if typ != "int" {
				return false
			}
		case "eq":
			switch o.Value.(type) {
			case string:
				if typ != "string" {
					return false
				}
			case bool:
				if typ != "bool" || o.Source == "slot" {
					return false
				}
			case int64:
				if typ != "int" {
					return false
				}
			default:
				return false
			}
		default:
			return false
		}
	}
	return true
}

func levelAllows(p wire.Policy, d Decision, undo bool) bool {
	level := p.Level
	if override, ok := p.Overrides[d.Phase]; ok {
		level = override
	} else if len(p.Overrides) != 0 && !validID(d.Phase) {
		return false
	}
	if level != "L0" && level != "L1" {
		return false
	}
	// Controls have no game prompt. Reserve undo at L1 since it could
	// reverse a strategic decision.
	if undo {
		return level == "L0"
	}
	seen := map[string]bool{}
	for _, tag := range d.Tags {
		if seen[tag] {
			return false
		}
		seen[tag] = true
		switch tag {
		case "strategic":
			if level == "L1" {
				return false
			}
		case "operational", "mechanical":
		case "forced":
			if len(d.Tags) != 1 {
				return false
			}
		default:
			return false
		}
	}
	return len(d.Tags) > 0
}

func checkDecision(p wire.Policy, r wire.Request, d Decision) string {
	action := r.Action
	if r.Cmd == "undo" {
		action = &wire.Action{Kind: "undo", Path: wire.Path{
			{Name: "kind", IDs: []string{"undo"}}, {Name: "to", Number: r.To},
		}}
	}
	unknown := d.Preview == nil || !levelAllows(p, d, r.Cmd == "undo")
	for _, o := range p.Orders {
		if o.Kind != action.Kind {
			continue
		}
		switch evaluate(o, action.Path, d.Preview) {
		case blocked:
			return blocked
		case confirm:
			unknown = true
		}
	}
	if unknown {
		return confirm
	}
	return ""
}

// Every matching input must pass. A known violation wins over missing
// evidence, including a later occurrence hidden beyond a preview stop.
func evaluate(o wire.Order, path wire.Path, prefix *wire.PreviewData) string {
	found, unknown := false, false
	test := func(value any) bool {
		found = true
		result := compare(o, value)
		unknown = unknown || result == confirm
		return result != blocked
	}
	if o.Source == "slot" {
		for _, step := range path {
			if step.Name != o.Field {
				continue
			}
			var value any
			switch {
			case step.Number != nil:
				value = *step.Number
			case o.Op == "excludes":
				value = step.IDs
			case len(step.IDs) == 1:
				value = step.IDs[0]
			}
			if !test(value) {
				return blocked
			}
		}
	} else if prefix != nil {
		unknown = prefix.Stop != nil
		for _, e := range prefix.Events {
			if e.Kind == o.Source && !test(e.Fields[o.Field]) {
				return blocked
			}
		}
	}
	if !found || unknown {
		return confirm
	}
	return ""
}

func compare(o wire.Order, value any) string {
	switch want := o.Value.(type) {
	case int64:
		got, ok := integer(value)
		if !ok || got < -wire.MaxInt || got > wire.MaxInt {
			return confirm
		}
		if o.Op == "eq" && got == want || o.Op == "le" && got <= want || o.Op == "ge" && got >= want {
			return ""
		}
	case string:
		if o.Op == "excludes" {
			ids, ok := value.([]string)
			if !ok || ids == nil {
				return confirm
			}
			if !slices.Contains(ids, want) {
				return ""
			}
		} else if got, ok := value.(string); !ok {
			return confirm
		} else if got == want {
			return ""
		}
	case bool:
		if got, ok := value.(bool); !ok {
			return confirm
		} else if got == want {
			return ""
		}
	default:
		return confirm
	}
	return blocked
}

// Match the signed Go scalar types accepted by the wire codec. In-memory
// preview events may not yet have made a wire round trip.
func integer(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	}
	return 0, false
}
