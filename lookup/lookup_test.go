package lookup_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/lookup"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/wire"
)

func ExampleOpen() {
	s, err := lookup.Open(plugin.Compose(demo.Game()), "", "DEMO", "demo-index-v1")
	if err != nil {
		panic(err)
	}
	for _, ref := range s.References() {
		rule, reject := s.Rule(ref)
		if reject == nil {
			fmt.Println(ref, rule.Entry.Title)
		}
	}
	// Output: DEMO:rules#1 Finish the demo
}

func TestBuiltins(t *testing.T) {
	var c plugin.Catalog
	b, err := lookup.Open(c, "", "BGE", "")
	if err != nil || len(b.References()) != 10 || !slices.IsSorted(b.References()) {
		t.Fatal(err)
	}
	d, err := lookup.Open(c, "", "demo", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, bad := d.Rule("BGE:wire#usage"); bad != nil || !slices.Equal(d.References(), []string{"DEMO:rules#1"}) {
		t.Fatal("protocol search scope")
	}
	if s, err := lookup.Open(c, "", "DEMO", b.Pin()); err == nil || s != nil {
		t.Fatal("stale pin")
	}
	if _, bad := d.Why("missing"); bad == nil || bad.Code != "UNKNOWN_REF" {
		t.Fatal("unknown ref", bad)
	}
	if _, bad := d.Grep("[", true); bad == nil || bad.Code != "USAGE" {
		t.Fatal("invalid regex", bad)
	}
}

func put(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

// Keep physical order distinct from lexical order and preserve the
// extraction profile's hash preimage. All entries and rulings are synthetic.
func writeBook(t *testing.T, root, id string) []string {
	t.Helper()
	dir := filepath.Join(root, "rulesindex", "books", id)
	var refs []string
	var data bytes.Buffer
	lock := strings.Repeat("a", 64)
	for i := 1; i <= 11; i++ {
		ref := fmt.Sprintf("%s:rules#%d", id, i)
		refs = append(refs, ref)
		e := wire.Entry{Ref: ref, Scheme: "decimal", Path: []string{"chapter"}, Title: id + " Rules", Kind: "rule", Text: "Body", Pages: []int64{1}, Flags: []string{}, Xrefs: []string{}, Amends: []string{}}
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		row := strings.TrimSuffix(string(b), `,"hash":""}`) + "}"
		h := sha256.Sum256([]byte(fmt.Sprintf(`["first","%s","icons-v1",%s]`, lock, row)))
		e.Hash = fmt.Sprintf("sha256:%x", h)
		if err := json.NewEncoder(&data).Encode(e); err != nil {
			t.Fatal(err)
		}
	}
	put(t, filepath.Join(dir, "entries.jsonl"), data.Bytes())
	put(t, filepath.Join(dir, "reviews.json"), []byte("{}"))
	put(t, filepath.Join(dir, "index.patch.yaml"), fmt.Appendf(nil, `{"rules":{"source":"manual","edition":"first","expectHash":"%s"}}`, lock))
	put(t, filepath.Join(dir, "manifest.json"), fmt.Appendf(nil, `{"game":"%s","entryCount":11,"flaggedCount":0,"entriesHash":"%x","sources":[{"source":"manual","edition":"first","sha256":"%s","pageCount":1,"entryCount":11,"flaggedCount":0}]}`, id, sha256.Sum256(data.Bytes()), lock))
	return refs
}

func fixture(t *testing.T, title string, books ...string) (string, []string) {
	t.Helper()
	root := t.TempDir()
	var refs, targets []string
	for _, book := range books {
		part := writeBook(t, root, book)
		refs = append(refs, part...)
		targets = append(targets, part[0])
	}
	var ledger []wire.Ruling
	for _, id := range []string{title + "-R0002", title + "-R0001"} {
		refs = append(refs, title+":rulings#"+id)
		ledger = append(ledger, wire.Ruling{ID: id, Game: title, Question: "Which?", SourceTier: "project", Status: "open", Affects: targets, Tests: []string{}, Citations: []wire.Citation{{Ref: refs[0], Edition: "first", Locator: "1"}}})
	}
	b, err := json.Marshal(ledger)
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(root, "games", strings.ToLower(title), "rulings-ledger.json"), b)
	return root, refs
}

func TestAdmissionsAndOrder(t *testing.T) {
	root, want := fixture(t, "TOY", "TOY")
	games := []plugin.Game{demo.Game()}
	games[0].Books = []string{"TOY"}
	catalog := plugin.Compose(games...)
	games[0].Books[0] = "OTHER"
	plugin.Entries(catalog)[0].Books[0] = "OTHER"
	if b, err := lookup.Open(plugin.Compose(games...), root, "TOY", ""); err == nil || b != nil {
		t.Fatal("unadmitted book")
	}
	s, err := lookup.Open(catalog, root, "toy", "")
	if err != nil {
		t.Fatal(err)
	}
	hits, bad := s.Grep("", false)
	if bad != nil || len(hits.Hits) != 10 || hits.Hits[1].Ref != "TOY:rules#10" {
		t.Fatal("Grep changed", hits, bad)
	}
	refs := s.References()
	if !slices.Equal(refs, want) {
		t.Fatal(refs)
	}
	for _, ref := range refs {
		r, bad := s.Rule(ref)
		if bad != nil || r.Entry.Ref != ref {
			t.Fatal(ref, bad)
		}
	}
	refs[0] = "changed"
	r, bad := s.Rule("1")
	if bad != nil || len(r.Rulings) != 2 {
		t.Fatal(bad)
	}
	r.Rulings[0].Affects[0] = "changed"
	why, bad := s.Why("1")
	if bad != nil || len(why.Chain) != 0 || len(why.Rulings) != 2 || why.Rulings[0].Affects[0] != want[0] || !slices.Equal(s.References(), want) {
		t.Fatal("mutable snapshot")
	}
	if _, err := lookup.Open(catalog, root, "TOY", s.Pin()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "games", "toy", "rulings-ledger.json"), []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	if b, err := lookup.Open(catalog, root, "TOY", s.Pin()); err == nil || b != nil {
		t.Fatal("accepted changed ledger")
	}
	if !slices.Equal(s.References(), want) {
		t.Fatal("live file dependency")
	}
}

func TestTwoBookReferences(t *testing.T) {
	// Exercise the installed two-namespace route using only its IDs.
	const title = "IMPERIUM"
	root, want := fixture(t, title, "DI", "ROI")
	catalog := plugin.Compose(plugin.Game{ID: "TOY", Books: []string{title}})
	s, err := lookup.Open(catalog, root, title, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.References(); !slices.Equal(got, want) {
		t.Fatalf("joined references %v, want %v", got, want)
	}
	if _, bad := s.Rule("1"); bad == nil || bad.Code != "UNKNOWN_REF" || len(bad.Fix) != 2 {
		t.Fatal("ambiguous anchor must require a book", bad)
	}
	for _, ref := range want {
		r, bad := s.Rule(ref)
		if bad != nil || r.Entry.Ref != ref {
			t.Fatal(ref, bad)
		}
		if strings.HasSuffix(ref, "#1") && len(r.Rulings) != 2 {
			t.Fatal("missing shared rulings", ref)
		}
	}
	// Grep still uses the lexical index, including the second namespace.
	hits, bad := s.Grep("ROI Rules", false)
	if bad != nil || len(hits.Hits) != 10 || hits.Hits[1].Ref != "ROI:rules#10" {
		t.Fatal(hits, bad)
	}
	if err := os.Remove(filepath.Join(root, "rulesindex", "books", "ROI", "reviews.json")); err != nil {
		t.Fatal(err)
	}
	if partial, err := lookup.Open(catalog, root, title, ""); err == nil || partial != nil {
		t.Fatal("accepted an incomplete second book")
	}
}
