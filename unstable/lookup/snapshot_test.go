package lookup

import (
	"bge.invalid/engine/kernel/wire"
	"slices"
	"strings"
	"testing"
)

func rule(t *testing.T, s *Snapshot, name string) wire.RuleData {
	t.Helper()
	r, bad := s.Rule(name)
	if bad != nil {
		t.Fatalf("%s rejected with %s", name, bad.Code)
	}
	return r
}

func TestProtocol(t *testing.T) {
	s, err := Open("", "BGE", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range strings.Fields("usage auth basis idempotency policy provider internal cursor control index") {
		r := rule(t, s, "BGE:wire#"+name)
		if r.Entry.Scheme != "entry" || r.Entry.Text == "" || !slices.Equal(r.Effective, []string{r.Entry.Ref}) {
			t.Error(name)
		}
	}
}

func TestAmendments(t *testing.T) {
	s := Snapshot{entries: map[string]wire.Entry{
		"A": {Ref: "A", Kind: "rule", Xrefs: []string{"B"}},
		"B": {Ref: "B", Kind: "faq", Amends: []string{"A"}},
		"C": {Ref: "C", Kind: "errata", Amends: []string{"B"}},
	}, amendments: map[string][]string{}}
	if !s.linkBook() {
		t.Fatal("valid graph rejected")
	}
	if r := rule(t, &s, "A"); !slices.Equal(r.Effective, []string{"C", "B", "A"}) {
		t.Fatal("amendment priority")
	}
	for _, target := range []string{"C", "missing"} {
		s.entries["A"] = wire.Entry{Ref: "A", Amends: []string{target}}
		s.amendments = map[string][]string{}
		if s.linkBook() {
			t.Fatal("cycle or missing amendment")
		}
	}
}
