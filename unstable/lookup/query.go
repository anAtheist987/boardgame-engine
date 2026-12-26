package lookup

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

// Only index complete components. In particular, decimal anchors are opaque
// strings, never floating point numbers or prefixes.
func (s *Snapshot) indexNames(game string) {
	for _, ref := range slices.Sorted(maps.Keys(s.entries)) {
		g, local, _ := strings.Cut(ref, ":")
		if g != game && !(game == "IMPERIUM" && (g == "DI" || g == "ROI")) {
			continue
		}
		s.searchable = append(s.searchable, ref)
		source, anchor, _ := strings.Cut(local, "#")
		book, _, _ := strings.Cut(source, "@")
		names := []string{anchor, "#" + anchor, local, book + "#" + anchor, g + ":" + book + "#" + anchor}
		if s.entries[ref].Scheme == "page" {
			_, topic, ok := strings.Cut(anchor, ".")
			if ok && topic != "" {
				names = append(names, topic)
			}
		}
		for _, name := range names {
			a := s.aliases[name]
			if len(a) == 0 || a[len(a)-1] != ref {
				s.aliases[name] = append(a, ref)
			}
		}
	}
}

func (s *Snapshot) resolve(name string) (string, *wire.Reject) {
	if _, ok := s.entries[name]; ok {
		return name, nil
	}
	alternatives := s.aliases[name]
	if len(alternatives) == 1 {
		return alternatives[0], nil
	}
	reject := wire.Failure("UNKNOWN_REF").Reject
	if len(alternatives) > 1 {
		reject.Message = "Ambiguous rule reference."
		for _, ref := range alternatives {
			game, _, _ := strings.Cut(ref, ":")
			if game == "DI" || game == "ROI" {
				game = "IMPERIUM"
			}
			reject.Fix = append(reject.Fix, "bge rule "+game+" "+ref)
		}
	}
	return "", reject
}

// Grep searches each title and body separately in stable reference order.
func (s *Snapshot) Grep(pattern string, regex bool) (wire.GrepData, *wire.Reject) {
	matches := func(text string) bool { return strings.Contains(text, pattern) }
	if regex {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return wire.GrepData{}, wire.Failure("USAGE").Reject
		}
		matches = re.MatchString
	}
	result := wire.GrepData{Hits: []wire.Hit{}}
	for _, ref := range s.searchable {
		e := s.entries[ref]
		if matches(e.Title) || matches(e.Text) {
			result.Hits = append(result.Hits, wire.Hit{Ref: ref, Title: e.Title})
			if len(result.Hits) == 10 {
				break
			}
		}
	}
	return result, nil
}

func (s *Snapshot) rank(ref string) int {
	if r, ok := s.rulings[ref]; ok {
		return priority[r.SourceTier]
	}
	switch kind := s.entries[ref].Kind; kind {
	case "errata", "faq":
		return priority[kind]
	default:
		return priority["rulebook"]
	}
}

func (s *Snapshot) compare(a, b string) int {
	return cmp.Or(cmp.Compare(s.rank(a), s.rank(b)), strings.Compare(a, b))
}

func copyEntry(e wire.Entry) wire.Entry {
	e.Flags = slices.Clone(e.Flags)
	e.Xrefs = slices.Clone(e.Xrefs)
	e.Path = slices.Clone(e.Path)
	e.Pages = slices.Clone(e.Pages)
	e.Amends = slices.Clone(e.Amends)
	return e
}

func copyRuling(r wire.Ruling) wire.Ruling {
	if r.Decision != nil {
		d := *r.Decision
		r.Decision = &d
	}
	r.Affects = slices.Clone(r.Affects)
	r.Tests = slices.Clone(r.Tests)
	r.Citations = slices.Clone(r.Citations)
	return r
}

// applicable walks incoming amendments only. Following outgoing targets or
// xrefs would import unrelated branches of a multi-target clarification.
func (s *Snapshot) applicable(ref string, seen map[string]bool) {
	if seen[ref] {
		return
	}
	seen[ref] = true
	for _, r := range s.affected[ref] {
		seen[r] = true
	}
	for _, change := range s.amendments[ref] {
		s.applicable(change, seen)
	}
}

// Rule returns the requested entry unchanged alongside its public context.
func (s *Snapshot) Rule(name string) (wire.RuleData, *wire.Reject) {
	ref, reject := s.resolve(name)
	if reject != nil {
		return wire.RuleData{}, reject
	}
	result := wire.RuleData{
		Entry: copyEntry(s.entries[ref]),
		FAQ:   []wire.Entry{}, Errata: []wire.Entry{},
		Rulings: []wire.Ruling{}, Effective: wire.Refs{},
	}
	seen := map[string]bool{}
	s.applicable(ref, seen)
	for _, key := range slices.SortedFunc(maps.Keys(seen), s.compare) {
		if r, ok := s.rulings[key]; ok {
			result.Rulings = append(result.Rulings, copyRuling(r))
			if r.Status == "open" {
				continue
			}
		} else if key != ref {
			e := copyEntry(s.entries[key])
			switch e.Kind {
			case "faq":
				result.FAQ = append(result.FAQ, e)
			case "errata":
				result.Errata = append(result.Errata, e)
			}
		}
		result.Effective = append(result.Effective, key)
	}
	return result, nil
}

// WhyRef has no play context. It cannot reveal whether a rule was applied.
func (s *Snapshot) WhyRef(name string) (wire.WhyData, *wire.Reject) {
	rule, reject := s.Rule(name)
	if reject != nil {
		return wire.WhyData{}, reject
	}
	ref := rule.Entry.Ref
	refs := wire.Refs{ref}
	if r, ok := s.rulings[ref]; ok {
		refs = append(slices.Clone(r.Affects), ref)
	}
	return wire.WhyData{RuleRef: refs, Chain: []wire.ChainStep{}, Rulings: rule.Rulings}, nil
}

// WhyEvent accepts only the caller's projected event and its projected steps.
// Copy the supplied chain in order. Do not infer operations from rule text,
// event fields, or any other seat's stream.
func (s *Snapshot) WhyEvent(event wire.StreamEvent, chain []wire.ChainStep) (wire.WhyData, *wire.Reject) {
	fault := wire.Failure("PROVIDER_FAULT").Reject
	if event.EventID <= 0 {
		return wire.WhyData{}, wire.Failure("UNKNOWN_REF").Reject
	}
	seen := map[string]bool{}
	collect := func(refs wire.Refs) bool {
		if len(refs) == 0 || !distinct(refs) {
			return false
		}
		for _, ref := range refs {
			if _, ok := s.entries[ref]; !ok || s.rulings[ref].Status == "open" {
				return false
			}
			s.applicable(ref, seen)
		}
		return true
	}
	if !collect(event.Event.RuleRef) {
		return wire.WhyData{}, fault
	}
	result := wire.WhyData{RuleRef: slices.Clone(event.Event.RuleRef), Chain: []wire.ChainStep{}, Rulings: []wire.Ruling{}}
	for _, step := range chain {
		if !collect(step.RuleRef) || !wire.ValidID(step.Operation) || !wire.ValidFields(step.Before) || !wire.ValidFields(step.After) {
			return wire.WhyData{}, fault
		}
		result.Chain = append(result.Chain, wire.ChainStep{
			Operation: step.Operation, RuleRef: slices.Clone(step.RuleRef),
			Before: maps.Clone(step.Before), After: maps.Clone(step.After),
		})
	}
	for _, ref := range slices.SortedFunc(maps.Keys(seen), s.compare) {
		if r, ok := s.rulings[ref]; ok && r.Status != "open" {
			result.Rulings = append(result.Rulings, copyRuling(r))
		}
	}
	return result, nil
}
