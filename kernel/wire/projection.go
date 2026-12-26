package wire

import (
	"slices"
	"strings"
)

// A namespace has unique public IDs. Whether they resolve in the selected
// catalog or are visible to this caller is checked by the authority.
func named[T any](rows []T, check func(T) (ID, bool)) bool {
	seen := make(map[ID]bool, len(rows))
	for _, row := range rows {
		id, ok := check(row)
		if !ok || !ValidID(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func viewOK(v View) bool {
	owner := func(id *ID) bool { return id == nil || ValidID(*id) }
	return named(v.Entities, func(e Entity) (ID, bool) {
		return e.ID, ValidID(e.Kind) && ValidID(e.At) && owner(e.Owner)
	}) && named(v.Zones, func(z Zone) (ID, bool) {
		return z.ID, ValidID(z.Kind) && owner(z.Owner)
	}) && named(v.Tracks, func(t Track) (ID, bool) {
		return t.ID, t.Min <= t.Value && t.Value <= t.Max
	}) && named(v.Panels, func(p Panel) (ID, bool) {
		return p.ID, ValidID(p.Widget)
	}) && named(v.Prompts, func(p Prompt) (ID, bool) {
		return p.ID, p.Ver > 0 && ValidID(p.Seat) && validRefs(p.RuleRef) &&
			(p.Join == "any" || p.Join == "ordered" || p.Join == "all") && len(p.Tags) > 0 && distinct(p.Tags) &&
			every(p.Tags, func(tag Tag) bool {
				return tag == "strategic" || tag == "operational" || tag == "mechanical" || tag == "forced" && len(p.Tags) == 1
			})
	})
}

func eventOK(e VisibleEvent) bool {
	return ValidID(e.Kind) && (e.Source == "engine" || e.Source == "referee") && validRefs(e.RuleRef)
}

func writtenEvents(events []StreamEvent, c CommitReceipt) bool {
	if len(events) == 0 || int64(len(events)) != c.Events[1]-c.Events[0]+1 {
		return false
	}
	for i, e := range events {
		if e.EventID != c.Events[0]+int64(i) || e.Rev != c.Rev || !eventOK(e.Event) {
			return false
		}
	}
	return true
}

// Both log and inbox return the last visible ID, or retain the caller's
// watermark when the page is empty.
func page[T any](rows []T, after Nat, limit int, check func(T) (Pos, bool)) bool {
	if after < 0 || len(rows) > limit {
		return false
	}
	var last Pos
	for _, row := range rows {
		id, ok := check(row)
		if !ok || id <= last {
			return false
		}
		last = id
	}
	return len(rows) == 0 || after == last
}

func nodeOK(n ActionNode) bool {
	s := n.Slot
	if !ValidID(s.Name) || !validRefs(s.RuleRef) || (n.Total != nil && *n.Total < 0) ||
		(n.Completeness != "paged" && n.Cursor != nil) || (n.Completeness == "paged" && len(n.Options) > 32) {
		return false
	}
	if !named(n.Options, func(o Option) (ID, bool) {
		if len(o.Path) == 0 || !pathOK(o.Path) {
			return o.ID, false
		}
		return o.ID, s.Kind != "subset" || !o.Leaf && one(o.Path[len(o.Path)-1], s.Name)
	}) {
		return false
	}
	count := int64(len(n.Options))
	switch n.Completeness {
	case "ranged":
		if s.Min == nil || s.Max == nil || *s.Min > *s.Max {
			return false
		}
		return s.Kind == "int" && s.Step != nil && *s.Step > 0 && count == 0 ||
			s.Kind == "subset" && s.Step == nil && *s.Min >= 0
	case "exact", "paged":
		if s.Min != nil || s.Max != nil || s.Step != nil || !(s.Kind == "enum" || s.Kind == "entity" || s.Kind == "space") {
			return false
		}
		if n.Completeness == "exact" {
			return n.Total != nil && *n.Total == count
		}
		return (n.Total == nil || *n.Total >= count) &&
			slices.IsSortedFunc(n.Options, func(a, b Option) int { return strings.Compare(a.ID, b.ID) })
	}
	return false
}

func entryOK(e Entry) bool {
	hash, ok := strings.CutPrefix(e.Hash, "sha256:")
	return ok && len(hash) == 64 && strings.Trim(hash, "0123456789abcdef") == "" &&
		ValidRef(e.Ref) && every(e.Xrefs, ValidRef) && every(e.Amends, ValidRef) &&
		slices.Contains([]string{"decimal", "page", "entry"}, e.Scheme) &&
		slices.Contains([]string{"rule", "faq", "errata", "example", "table", "glossary"}, e.Kind) &&
		(len(e.Pages) == 0 || e.Pages[0] > 0 && slices.IsSorted(e.Pages) && distinct(e.Pages))
}

func rulingOK(r Ruling) bool {
	number, ok := strings.CutPrefix(r.ID, r.Game+"-R")
	text := func(s string) bool { return strings.TrimSpace(s) != "" }
	citationOK := func(c Citation) bool {
		return text(c.Ref) && text(c.Edition) && text(c.Locator)
	}
	if r.Status == "open" {
		if r.Decision != nil {
			return false
		}
	} else if r.Decision == nil || !text(*r.Decision) || len(r.Tests) == 0 {
		return false
	}
	return ok && ValidID(r.Game) && refGame(r.Game) && len(number) >= 4 && strings.Trim(number, "0123456789") == "" &&
		text(r.Question) && text(r.SourceTier) && text(r.Status) && validRefs(r.Affects) &&
		len(r.Citations) > 0 && distinct(r.Citations) && every(r.Citations, citationOK) && distinct(r.Tests) && every(r.Tests, text)
}
