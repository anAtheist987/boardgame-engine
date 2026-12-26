// Package lookup queries public rules without starting a server. It has no
// play context. Ask a bound seat for "why" with an eventId to explain play.
package lookup

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"bge.invalid/engine/plugin"
	index "bge.invalid/engine/unstable/lookup"
	"bge.invalid/engine/wire"
)

// Snapshot is a verified immutable edition, safe for concurrent readers.
type Snapshot struct{ book *index.Snapshot }

// Open checks the book against the program's admissions and verifies the
// installed inputs under an absolute trusted root. No game loader runs.
// DEMO and BGE are built in and need neither a root nor a registration.
// Use an empty pin only to select the trusted active edition. Otherwise an
// exact pin is required, with no fallback to another edition.
func Open(catalog plugin.Catalog, root, book, pin string) (*Snapshot, error) {
	book = strings.ToUpper(book)
	if book != "DEMO" && book != "BGE" {
		admitted := false
		for _, g := range plugin.Entries(catalog) {
			if slices.Contains(g.Books, book) {
				admitted = true
				break
			}
		}
		if !admitted || !filepath.IsAbs(root) {
			return nil, errors.New("book unavailable")
		}
	}
	s, err := index.Open(root, book, pin)
	if err != nil {
		return nil, err
	}
	return &Snapshot{book: s}, nil
}

// Pin identifies this exact edition for a subsequent Open.
func (s *Snapshot) Pin() string { return s.book.Pin() }

// Rule resolves an exact reference or unique shorthand with its amendments.
func (s *Snapshot) Rule(ref string) (wire.RuleData, *wire.Reject) { return s.book.Rule(ref) }

// Grep returns at most ten hits in stable reference order. By default it
// matches literal substrings. Set regex for Go regular expressions.
func (s *Snapshot) Grep(pattern string, regex bool) (wire.GrepData, *wire.Reject) {
	return s.book.Grep(pattern, regex)
}

// Why explains a public reference with an empty event chain.
func (s *Snapshot) Why(ref string) (wire.WhyData, *wire.Reject) { return s.book.WhyRef(ref) }

// References returns a fresh list of fully qualified references. It visits
// books in the title's declared order, entries in each book's input order,
// then rulings in ledger order. Built-ins use lexical order. Pass each
// reference to Rule, even when several books share the same short anchor.
func (s *Snapshot) References() []string { return s.book.References() }
