package lookup

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

var rulingSuffix = regexp.MustCompile(`^-R[0-9]{4,}$`)
var priority = map[string]int{"errata": 1, "faq": 2, "rulebook": 3, "designer": 4, "project": 5}

func (s *Snapshot) loadLedger(game string, raw []byte, editions map[string]string) error {
	var ledger []wire.Ruling
	if !closed(raw, &ledger) {
		return errors.New("invalid rulings ledger")
	}
	for _, r := range ledger {
		ref := game + ":rulings#" + r.ID
		if _, exists := s.entries[ref]; exists || !validRuling(game, r, editions) {
			return errors.New("invalid or repeated ruling")
		}
		s.rulings[ref] = r
		s.bookOrder = append(s.bookOrder, ref)
		text := r.Status + " (" + r.SourceTier + ")"
		if r.Decision != nil {
			text += " " + *r.Decision
		}
		xrefs := slices.Clone(r.Affects)
		for _, c := range r.Citations {
			if !slices.Contains(xrefs, c.Ref) {
				xrefs = append(xrefs, c.Ref)
			}
		}
		s.entries[ref] = metadata(ref, r.Question, text, xrefs)
		for _, target := range r.Affects {
			s.affected[target] = append(s.affected[target], ref)
		}
	}
	return nil
}

func validRuling(game string, r wire.Ruling, editions map[string]string) bool {
	suffix, ok := strings.CutPrefix(r.ID, game)
	if r.Game != game || !ok || !rulingSuffix.MatchString(suffix) ||
		blank(r.Question) || priority[r.SourceTier] == 0 || len(r.Affects) == 0 || len(r.Citations) == 0 ||
		!distinct(r.Affects) || !distinct(r.Tests) {
		return false
	}
	for _, ref := range r.Affects {
		if editions[ref] == "" {
			return false
		}
	}
	seen := map[wire.Citation]bool{}
	for _, c := range r.Citations {
		if seen[c] || blank(c.Edition) || blank(c.Locator) || editions[c.Ref] != c.Edition {
			return false
		}
		seen[c] = true
	}
	switch r.Status {
	case "open":
		return r.Decision == nil
	case "confirmed", "provisional":
		return (r.Status == "provisional") == (r.SourceTier == "project") && r.Decision != nil && !blank(*r.Decision) && len(r.Tests) > 0
	default:
		return false
	}
}

func metadata(ref, title, text string, xrefs []string) wire.Entry {
	_, id, _ := strings.Cut(ref, "#")
	e := wire.Entry{Ref: ref, Scheme: "entry", Path: []string{id}, Title: title, Text: text, Kind: "glossary",
		Pages: []wire.Pos{}, Xrefs: xrefs, Amends: []string{}, Flags: []string{}}
	// Metadata has no physical page. Digest its canon-v1 entry with hash empty.
	e.Hash, _ = wire.Digest(e)
	return e
}

func (s *Snapshot) addDemoRule() {
	const ref = "DEMO:rules#1"
	e := wire.Entry{
		Ref: ref, Scheme: "decimal", Path: []string{"1"}, Kind: "rule",
		Title: "Finish the demo",
		Text:  "This demo has one seat. When the game starts, your only action is finish. It emits the ended event and leaves the final view empty.",
		Pages: []wire.Pos{}, Xrefs: []string{}, Amends: []string{}, Flags: []string{},
	}
	e.Hash, _ = wire.Digest(e)
	s.entries[ref] = e
}

func (s *Snapshot) addProtocol() {
	for id, text := range map[string]string{
		"usage":       "Use a complete wire v1 request with the fields for one command.",
		"auth":        "Only an authorized principal may use a bound seat.",
		"basis":       "Use the prompt ID and version in the current seat view.",
		"idempotency": "Retry a write with its original command ID and unchanged request.",
		"policy":      "Seat policy and the active lease determine which actions are permitted.",
		"provider":    "The game requires an available provider and its pinned rules.",
		"internal":    "A storage or service failure can leave the outcome of a write uncertain.",
		"cursor":      "Continue an expansion with its issued cursor, path and basis.",
		"control":     "Only offered controls are available at the current seat revision.",
		"index":       "Use an exact reference or an unambiguous shorthand in the selected edition.",
	} {
		ref := "BGE:wire#" + id
		s.entries[ref] = metadata(ref, "Wire v1 "+id, text, []string{})
	}
}
