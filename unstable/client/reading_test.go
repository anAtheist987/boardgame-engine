package client

import (
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func TestReadingAmendments(t *testing.T) {
	decision := "Move one space."
	d := wire.RuleData{
		Entry:  wire.Entry{Title: "Movement", Text: "First paragraph.\nSecond paragraph.", Hash: "private digest"},
		Errata: []wire.Entry{{Text: "Corrected text."}},
		FAQ:    []wire.Entry{{Text: "An answer."}},
		Rulings: []wire.Ruling{
			{Status: "open", Question: "Which direction?"},
			{Status: "provisional", SourceTier: "project", Question: "How far?", Decision: &decision, Tests: []string{"TestNeverPrint"}, Citations: []wire.Citation{{Locator: "notes.pdf"}}},
		},
	}
	var b page
	Output{}.rulePage(&b, d)
	for _, part := range []string{"Movement\n\nFirst paragraph.\nSecond paragraph.", "Correction", "Corrected text.", "Clarification", "An answer.", "Still open: Which direction?", "BGE reading: Move one space."} {
		if !strings.Contains(b.String(), part) {
			t.Errorf("missing %q in %s", part, b.String())
		}
	}
	for _, part := range []string{"TestNeverPrint", "notes.pdf", "private digest", "provisional"} {
		if strings.Contains(b.String(), part) {
			t.Fatalf("metadata leaked: %s", b.String())
		}
	}
}
