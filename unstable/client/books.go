package client

import (
	"encoding/json"
	"io"
	"maps"
	"slices"
	"strings"
	"unicode"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/client/messages"
	"bge.invalid/engine/unstable/lookup"
)

// Catalog supplies optional title-specific browsing and presentation.
// It never provides rule text or a match pin to a bound seat.
type Catalog interface {
	Installed(root, lang string, details bool) map[string]string
	Names(query, lang string, details bool) map[string]string
	Titles(root, game string) map[string]string
	Navigation(root string, entry wire.Entry) (next, part, mention string)
	ShortForms(root, game, lang, text string) []string
	Missing(root, game string, contents bool) string
	Search(root, game, pin, words string) ([]wire.Hit, []string)
	Terms(root, game, words string) []string
	Explanation(root string, entry wire.Entry) (string, string)
	Contents(root, game, lang string, details bool) (string, error)
	Reference(root, game, pin, key string) string
	Title(book string) string
	HostedCommand() string
	HasScenario(root string) bool
	Line(lang, key string) string
	Message(lang, key string, fields map[string]string) (messages.Text, bool)
}

type Item struct{ ID, Trigger string }
type Description struct {
	Name    string `json:"name"`
	Text    string `json:"text"`
	RuleRef string `json:"ruleRef"`
}

// Explainer adapters live at title registration, keeping public material
// independent of a match, seat, or game-specific types in the client.
type Explainer interface {
	Explain(id, trigger, lang string) (Description, bool)
}

func (o Output) Explain(out io.Writer, item Item, title Explainer) int {
	if title != nil {
		if d, ok := title.Explain(item.ID, item.Trigger, o.Lang); ok {
			if !o.Human {
				return localJSON(out, d)
			}
			var b page
			b.line("%s", d.Name)
			b.line("%s", d.Text)
			b.line("%s", o.line("RULE.label", "{ref}", d.RuleRef))
			return writeResult(out, b.Bytes(), 0)
		}
	}
	return o.Write(out, wire.Failure("UNSUPPORTED"), "UNSUPPORTED.explain")
}

func localJSON(out io.Writer, v any) int {
	if json.NewEncoder(out).Encode(v) != nil {
		return wire.ExitInternal
	}
	return wire.ExitOK
}

// Book is only for unbound callers. Never look for books relative to a
// seat directory or fall back to local files after a transport failure.
func (o Output) Book(out io.Writer, root string, contents bool) int {
	r := o.Request
	o.bookRoot = root
	game := strings.ToLower(r.Game)
	if game == "" && contents {
		return o.library(out, root)
	}
	unavailable := func() int {
		if o.Human && o.Plain && o.Catalog != nil {
			if file := o.Catalog.Missing(root, game, contents); file != "" {
				var b page
				b.line("%s", o.line("RULE.not_found", "{file}", file))
				b.line("  %s", o.ruleLink("bge rule"))
				return writeResult(out, b.Bytes(), wire.ExitInternal)
			}
		}
		return o.Write(out, wire.Failure("RULES_PINNED"), "RULES_PINNED.rule_missing_ledger")
	}
	if root == "" && game != "demo" && game != "bge" {
		return unavailable()
	}
	if contents {
		var text string
		if o.Catalog != nil {
			var err error
			lang := ""
			if o.Human {
				lang = o.Lang
			}
			text, err = o.Catalog.Contents(root, game, lang, !o.Plain)
			if err != nil {
				return unavailable()
			}
		} else if game == "demo" {
			// The standalone example has one built-in entry and no private index.
			index, err := lookup.Open("", game, "")
			if err != nil {
				return unavailable()
			}
			entry, rejection := index.Rule("1")
			if rejection != nil {
				return unavailable()
			}
			text = "[DEMO:rules]\n1 | " + entry.Entry.Title
		} else {
			return unavailable()
		}
		if !o.Human {
			return localJSON(out, map[string]string{"contents": text})
		}
		text = o.displayContents(game, text)
		var b page
		if o.Lang == "zh" && o.Plain {
			b.line("%s", o.line("RULE.contents_title"))
		}
		for _, line := range strings.Split(text, "\n") {
			b.line("%s", line)
		}
		// The left column contains ask's own handles.
		for _, line := range strings.Split(text, "\n") {
			key, _, ok := strings.Cut(line, " | ")
			if !ok {
				continue
			}
			if cmd := ruleCommand(game, key); cmd != "" {
				b.line("%s", o.line("RULE.contents", "{command}", o.ruleLink(cmd)))
				break
			}
		}
		return writeResult(out, b.Bytes(), 0)
	}
	index, err := lookup.Open(root, game, "")
	if err != nil {
		return unavailable()
	}
	var data wire.Data
	var reject *wire.Reject
	if r.Grep != nil {
		data, reject = index.Grep(*r.Grep, r.Regex)
	} else {
		data, reject = index.Rule(r.Ref)
		if reject != nil && game != "bge" && o.Catalog != nil {
			// Accept a short handle only after rechecking the exact citation
			// against the same verified snapshot.
			ref := o.Catalog.Reference(root, game, index.Pin(), r.Ref)
			if wire.ValidRef(ref) {
				if entry, e := index.Rule(ref); e == nil && entry.Entry.Ref == ref {
					data, reject = entry, nil
				}
			}
		}
	}
	if o.Human && (o.Plain || o.Lang == "zh") {
		// A word search never replaces an ambiguous or malformed reference,
		// a regular expression or any program's response.
		hits, grep := data.(wire.GrepData)
		query := ""
		if grep && reject == nil && !r.Regex && (len(hits.Hits) == 0 || hasHan(*r.Grep)) {
			query = *r.Grep
		} else if reject != nil && reject.Code == "UNKNOWN_REF" && len(reject.Fix) == 0 && wordsOnly(r.Ref) {
			query = r.Ref
		}
		var terms []string
		if query != "" && o.Catalog != nil {
			ranked, used := o.Catalog.Search(root, game, index.Pin(), query)
			if len(ranked) > 0 {
				hits.Hits, terms, grep, reject = ranked, used, true, nil
			}
		}
		if !grep && query != "" && reject != nil {
			if plain, e := index.Grep(query, false); e == nil && len(plain.Hits) > 0 {
				hits, grep, reject = plain, true, nil
			}
		}
		if grep && reject == nil && (o.Plain || query != "") {
			var b page
			// Only a public search can suggest opening the offline contents.
			if len(hits.Hits) == 0 && o.Plain && o.Lang == "zh" {
				t, fromTitle := o.lookupGuidance("EMPTY.rule_grep")
				separator := " "
				if !fromTitle {
					t.Why = o.line("RULE.search_original")
					separator = ""
				}
				b.hint(t, separator)
				return writeResult(out, b.Bytes(), wire.ExitOK)
			}
			keys := make(map[string]string)
			for _, hit := range hits.Hits {
				if _, anchor, ok := strings.Cut(hit.Ref, "#"); ok && wire.ValidID(anchor) {
					if entry, e := index.Rule(anchor); e == nil && entry.Entry.Ref == hit.Ref {
						keys[hit.Ref] = anchor
					}
				}
			}
			o.search(&b, hits.Hits, keys, terms)
			return writeResult(out, b.Bytes(), wire.ExitOK)
		}
	}
	if reject != nil {
		resp := wire.Failure(reject.Code)
		resp.Reject = reject
		key := ""
		if r.Regex && reject.Code == "USAGE" {
			key = "USAGE.bad_grep_regex"
		}
		return o.Write(out, resp, key)
	}
	resp := wire.Response{V: wire.Version, OK: true, Data: data, Next: []string{}, Now: wire.Now{Yours: []string{}, WaitingOn: []string{}, Where: []string{}}}
	return o.Write(out, resp, "")
}

func (o Output) library(out io.Writer, root string) int {
	books := map[string]string{}
	if o.Catalog != nil {
		books = o.Catalog.Installed(root, o.Lang, o.Human && !o.Plain)
	}
	books["demo"] = o.line("RULE.trial")
	if o.Human {
		books["demo"] = o.bilingual(books["demo"], messages.Line("en", "RULE.trial"))
	}
	var b page
	b.line("%s", o.line("RULE.library"))
	var rows []map[string]string
	for _, game := range slices.Sorted(maps.Keys(books)) {
		if !wire.ValidID(game) {
			continue
		}
		command := "bge rule " + game
		if o.Human {
			b.line("  %s  |  %s", books[game], o.ruleLink(command))
		} else {
			rows = append(rows, map[string]string{"game": game, "name": books[game], "command": command})
		}
	}
	if !o.Human {
		return localJSON(out, map[string]any{"books": rows})
	}
	return writeResult(out, b.Bytes(), wire.ExitOK)
}

func hasHan(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) })
}

func wordsOnly(text string) bool {
	return len(text) <= 4096 && strings.ContainsFunc(text, unicode.IsLetter) && !strings.ContainsAny(text, ":#@")
}
