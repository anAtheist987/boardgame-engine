// Package lookup serves immutable, edition-bound rule indexes.
package lookup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

// Snapshot contains one checked title and the wire v1 protocol entries.
type Snapshot struct {
	pin        string
	entries    map[string]wire.Entry
	amendments map[string][]string // target to incoming changes
	rulings    map[string]wire.Ruling
	affected   map[string][]string
	aliases    map[string][]string
	searchable []string
	bookOrder  []string // verified input order, independent of Grep's lexical order
}

func (s *Snapshot) Pin() string { return s.pin }

// References lists the same title-specific set that Grep searches. Built-in
// indexes have no input files, so use their stable search order.
func (s *Snapshot) References() []string {
	if s.bookOrder == nil {
		return slices.Clone(s.searchable)
	}
	return slices.Clone(s.bookOrder)
}

var (
	gameName   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
	shaHex     = regexp.MustCompile(`^[a-f0-9]{64}$`)
	errInvalid = errors.New("invalid rule snapshot")
)

func checksum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Open loads each input once. Only the offline admission process can establish
// trust in the active files. A match must supply the pin from that admission.
func Open(root, game, expectedPin string) (*Snapshot, error) {
	return openCatalog(os.DirFS(root), game, expectedPin)
}

func openCatalog(root fs.FS, game, expectedPin string) (*Snapshot, error) {
	if !gameName.MatchString(game) {
		return nil, errInvalid
	}
	game = strings.ToUpper(game)
	s := &Snapshot{
		entries:    make(map[string]wire.Entry),
		amendments: make(map[string][]string),
		rulings:    make(map[string]wire.Ruling),
		affected:   make(map[string][]string),
		aliases:    make(map[string][]string),
	}
	// DESIGN §3.6 is a built-in fixture. Its provider uses a named pin,
	// and its rule has no physical book, ledger or per-match state.
	if game == "DEMO" {
		const pin = "demo-index-v1"
		if expectedPin != "" && expectedPin != pin {
			return nil, errors.New("rule pin mismatch")
		}
		s.pin = pin
		s.addProtocol()
		s.addDemoRule()
		s.indexNames(game)
		return s, nil
	}
	hashes := map[string]string{}
	if game != "BGE" {
		books := []string{game}
		if game == "IMPERIUM" {
			books = []string{"DI", "ROI"}
		}
		editions := map[string]string{}
		for _, id := range books {
			files := map[string][]byte{}
			prefix := ""
			if len(books) > 1 {
				prefix = id + "/"
			}
			for _, name := range []string{"index.patch.yaml", "manifest.json", "entries.jsonl", "reviews.json"} {
				b, err := fs.ReadFile(root, path.Join("rulesindex", "books", id, name))
				if err != nil {
					return nil, fmt.Errorf("unavailable rule input %s%s", prefix, name)
				}
				files[name] = b
				hashes[prefix+name] = checksum(b)
			}
			// Validate counts, reviews and amendment edges in each namespace before joining.
			part := &Snapshot{entries: map[string]wire.Entry{}, amendments: map[string][]string{}}
			qualified, err := part.loadBook(id, files)
			if err != nil {
				return nil, err
			}
			maps.Copy(editions, qualified)
			maps.Copy(s.entries, part.entries)
			maps.Copy(s.amendments, part.amendments)
			s.bookOrder = append(s.bookOrder, part.bookOrder...)
		}
		const ledger = "rulings-ledger.json"
		raw, err := fs.ReadFile(root, path.Join("games", strings.ToLower(game), ledger))
		if err != nil {
			return nil, fmt.Errorf("unavailable rule input %s", ledger)
		}
		hashes[ledger] = checksum(raw)
		if err := s.loadLedger(game, raw, editions); err != nil {
			return nil, err
		}
	}
	s.addProtocol()
	if game == "BGE" {
		// Protocol-only lookups are pinned to the registered wire metadata.
		for ref, e := range s.entries {
			hashes[ref] = strings.TrimPrefix(e.Hash, "sha256:")
		}
	}
	pin, err := wire.Digest(hashes)
	if err != nil || expectedPin != "" && expectedPin != pin {
		return nil, errors.New("rule pin mismatch")
	}
	s.pin = pin
	s.indexNames(game)
	return s, nil
}

type manifest struct {
	Game         string   `json:"game"`
	Sources      []source `json:"sources"`
	EntryCount   int      `json:"entryCount"`
	FlaggedCount int      `json:"flaggedCount"`
	EntriesHash  string   `json:"entriesHash"`
}

type source struct {
	Source       string `json:"source"`
	Edition      string `json:"edition"`
	SHA256       string `json:"sha256"`
	PageCount    int64  `json:"pageCount"`
	EntryCount   int    `json:"entryCount"`
	FlaggedCount int    `json:"flaggedCount"`
}

type review struct {
	Hash          string   `json:"hash"`
	Flags         []string `json:"flags"`
	PageImageHash []string `json:"pageImageHash"`
	Reviewer      string   `json:"reviewer"`
}

// A canonical round trip also catches wrong-case and absent keys, unexpected
// nulls, invalid Unicode and duplicate members that encoding/json accepts.
func closed(raw []byte, dst any) bool {
	input, err := wire.CanonicalJSON(raw)
	if err != nil || json.Unmarshal(raw, dst) != nil {
		return false
	}
	output, err := wire.Canonical(dst)
	return err == nil && bytes.Equal(input, output)
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }

func distinct(values []string) bool {
	seen := map[string]bool{}
	for _, v := range values {
		if blank(v) || seen[v] {
			return false
		}
		seen[v] = true
	}
	return true
}

func (s *Snapshot) loadBook(game string, files map[string][]byte) (map[string]string, error) {
	var m manifest
	var reviews map[string]review
	// The extraction profile is open-ended. Read only its source locks.
	var profiles map[string]struct{ Source, Edition, ExpectHash string }
	patch := files["index.patch.yaml"]
	if _, err := wire.CanonicalJSON(patch); err != nil || json.Unmarshal(patch, &profiles) != nil {
		return nil, errors.New("invalid extraction profile")
	}
	data := files["entries.jsonl"]
	if !closed(files["manifest.json"], &m) || m.Game != game || len(m.Sources) == 0 || len(m.Sources) != len(profiles) ||
		m.EntryCount <= 0 || m.EntriesHash != checksum(data) || !bytes.HasSuffix(data, []byte("\n")) {
		return nil, errors.New("invalid rule manifest")
	}
	if !closed(files["reviews.json"], &reviews) || len(reviews) != m.FlaggedCount {
		return nil, errors.New("invalid rule reviews")
	}
	editions := make(map[string]string)
	for _, src := range m.Sources {
		if src.EntryCount <= 0 || src.PageCount <= 0 || blank(src.Edition) || !shaHex.MatchString(src.SHA256) {
			return nil, errInvalid
		}
		flags := 0
		images := map[int64]string{}
		book := ""
		for i := 0; i < src.EntryCount; i++ {
			line, rest, ok := bytes.Cut(data, []byte("\n"))
			data = rest
			var e wire.Entry
			if !ok || !closed(line, &e) || !wire.ValidRef(e.Ref) || s.entries[e.Ref].Ref != "" {
				return nil, errors.New("invalid or repeated entry")
			}
			prefix, _, _ := strings.Cut(e.Ref, "#")
			g, qualified, _ := strings.Cut(prefix, ":")
			name, edition, explicit := strings.Cut(qualified, "@")
			if i == 0 {
				book = name
				p, found := profiles[name]
				if !found || path.Base(p.Source) != src.Source || p.Edition != src.Edition || p.ExpectHash != src.SHA256 {
					return nil, errors.New("source lock mismatch")
				}
				delete(profiles, name)
			}
			if g != game || name != book || explicit && edition != src.Edition || !validEntry(e, src, line) {
				return nil, errors.New("invalid rule entry or hash")
			}
			if len(e.Flags) > 0 {
				flags++
				r, found := reviews[e.Ref]
				if !found || r.Hash != e.Hash || !slices.Equal(r.Flags, e.Flags) || blank(r.Reviewer) || len(r.PageImageHash) != len(e.Pages) {
					return nil, errors.New("missing or stale rule review")
				}
				for j, page := range e.Pages {
					h := r.PageImageHash[j]
					if !shaHex.MatchString(h) || images[page] != "" && images[page] != h {
						return nil, errors.New("invalid page review")
					}
					images[page] = h
				}
				delete(reviews, e.Ref)
			}
			editions[e.Ref] = src.Edition
			s.entries[e.Ref] = e
			s.bookOrder = append(s.bookOrder, e.Ref)
		}
		if flags != src.FlaggedCount {
			return nil, errInvalid
		}
	}
	if len(data) != 0 || len(s.entries) != m.EntryCount || len(reviews) != 0 {
		return nil, errInvalid
	}
	if !s.linkBook() {
		return nil, errors.New("unresolved or cyclic rule links")
	}
	return editions, nil
}

func validEntry(e wire.Entry, src source, line []byte) bool {
	if blank(e.Text) || blank(e.Title) || len(e.Path) == 0 || len(e.Pages) == 0 ||
		!distinct(e.Flags) || !distinct(e.Xrefs) || !distinct(e.Amends) {
		return false
	}
	if e.Scheme != "decimal" && e.Scheme != "page" && e.Scheme != "entry" {
		return false
	}
	switch e.Kind {
	case "faq", "errata":
		if len(e.Amends) == 0 {
			return false
		}
	case "rule", "example", "table", "glossary":
	default:
		return false
	}
	var prev int64
	for _, page := range e.Pages {
		if page <= prev || page > src.PageCount {
			return false
		}
		prev = page
	}
	// index.py appends hash last. Keep the exact Python-encoded member order
	// and markup, excluding that last field, for its icons-v1 preimage.
	row, ok := bytes.CutSuffix(line, []byte(`,"hash":"`+e.Hash+`"}`))
	if !ok {
		return false
	}
	header, _ := json.Marshal([]string{src.Edition, src.SHA256, "icons-v1"})
	raw := append(header[:len(header)-1], ',')
	raw = append(raw, row...)
	raw = append(raw, '}', ']')
	return e.Hash == "sha256:"+checksum(raw)
}

func (s *Snapshot) linkBook() bool {
	for ref, e := range s.entries {
		for _, target := range e.Xrefs {
			if _, ok := s.entries[target]; !ok {
				return false
			}
		}
		for _, target := range e.Amends {
			if _, ok := s.entries[target]; !ok {
				return false
			}
			s.amendments[target] = append(s.amendments[target], ref)
		}
	}
	// Xrefs may be reciprocal. Only the amendment graph must be acyclic.
	visiting, done := map[string]bool{}, map[string]bool{}
	var visit func(string) bool
	visit = func(ref string) bool {
		if done[ref] {
			return true
		}
		if visiting[ref] {
			return false
		}
		visiting[ref] = true
		for _, child := range s.amendments[ref] {
			if !visit(child) {
				return false
			}
		}
		delete(visiting, ref)
		done[ref] = true
		return true
	}
	for ref := range s.entries {
		if !visit(ref) {
			return false
		}
	}
	return true
}
