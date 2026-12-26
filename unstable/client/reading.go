package client

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/client/messages"
)

func (o Output) line(key string, fields ...string) string {
	return messages.Line(o.Lang, key, fields...)
}

// Break only at words and paragraph boundaries. As in the detailed view,
// every line goes through page.line to escape terminal control characters.
func (b *page) paragraph(text string) {
	for _, paragraph := range strings.Split(strings.TrimSpace(text), "\n") {
		line := ""
		for _, word := range strings.Fields(paragraph) {
			if line != "" && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) > 78 {
				b.line("%s", line)
				line = ""
			}
			if line != "" {
				line += " "
			}
			line += word
		}
		b.line("%s", line)
	}
}

func (o Output) rulings(b *page, rs []wire.Ruling) {
	for _, r := range rs {
		b.line("")
		if r.Decision == nil || r.Status == "open" {
			b.paragraph(o.line("RULE.open", "{question}", r.Question))
			continue
		}
		b.paragraph(r.Question)
		key := "RULE.confirmed"
		if r.SourceTier == "project" {
			key = "RULE.project"
		}
		b.paragraph(o.line(key, "{decision}", *r.Decision))
	}
}

// Some indexes flatten lists and repeat the printed heading in the body.
// Restore the boundaries without changing the words of the rule.
var listStart = regexp.MustCompile(`[ \t]+([\x{2022}\x{25ca}]|[0-9]{1,2}\.)[ \t]+`)

func ruleBody(e wire.Entry) string {
	text := strings.TrimSpace(e.Text)
	_, anchor, _ := strings.Cut(e.Ref, "#")
	for _, sep := range []string{" ", ". "} {
		if heading := anchor + sep + e.Title; anchor != "" && strings.HasPrefix(text, heading+" ") {
			text = strings.TrimSpace(strings.TrimPrefix(text, heading))
			break
		}
	}
	return listStart.ReplaceAllString(text, "\n$1 ")
}

// The index provides the original text but no language tag. Exclude
// the translated trial and passages that already use Han characters.
func (o Output) bookLanguage(b *page, d wire.RuleData) {
	if o.Lang != "zh" || d.Entry.Ref == trialRule {
		return
	}
	text := d.Entry.Text
	if strings.IndexFunc(text, func(r rune) bool { return unicode.In(r, unicode.Han) }) < 0 && strings.IndexFunc(text, func(r rune) bool { return unicode.In(r, unicode.Latin) }) >= 0 {
		b.line("%s", o.line("LANG.book"))
	}
}

func (o Output) chineseReading(b *page, d wire.RuleData) bool {
	if o.Lang != "zh" || d.Entry.Ref == trialRule || o.Catalog == nil {
		return false
	}
	title, text := o.Catalog.Explanation(o.bookRoot, d.Entry)
	if title == "" {
		return false
	}
	b.paragraph(title)
	if text == "" {
		o.bookLanguage(b, d)
		return true
	}
	b.paragraph(text)
	b.line("")
	b.line("%s", o.line("RULE.original"))
	return true
}

func (o Output) rulePage(b *page, d wire.RuleData) {
	translated := o.chineseReading(b, d)
	if !translated {
		o.bookLanguage(b, d)
	}
	// Ledger entries already appear in Rulings with their question and
	// decision. Their synthetic glossary text is for the detailed report.
	if !strings.Contains(d.Entry.Ref, ":rulings#") || len(d.Rulings) == 0 {
		entry := o.displayEntry(d.Entry)
		if !translated {
			b.paragraph(entry.Title)
			b.line("")
		}
		b.paragraph(ruleBody(entry))
	}
	for _, group := range []struct {
		key     string
		entries []wire.Entry
	}{{"RULE.correction", d.Errata}, {"RULE.answer", d.FAQ}} {
		for _, e := range group.entries {
			b.line("")
			b.line("%s  %s", o.line(group.key), o.heading(e))
			b.paragraph(e.Text)
		}
	}
	o.rulings(b, d.Rulings)
	o.ruleFooter(b, d.Entry, b.String())
}

func (o Output) bookFor(ref string) string {
	game := ruleGame(ref)
	if game != "" && o.Catalog != nil {
		return o.Catalog.Title(game)
	}
	return game
}

// Use the exact citation unless lookup verified a shorter, unique handle.
func ruleCommand(game, ref string) string {
	if !wire.ValidID(game) || !wire.ValidRef(ref) && !wire.ValidID(ref) {
		return ""
	}
	return "bge rule " + strings.ToLower(game) + " " + ref
}

// A copied command must still select the player screen on a pipe.
// Keep the existing bare commands in technical reports.
func (o Output) ruleLink(command string) string {
	if o.Human && o.Plain && command != "" && !strings.HasSuffix(command, " --human") {
		return command + " --human"
	}
	return command
}

func (o Output) search(b *page, hits []wire.Hit, keys map[string]string, terms []string) {
	if len(terms) > 0 {
		b.line("%s", o.line("RULE.terms", "{words}", strings.Join(terms, " ")))
	}
	if len(hits) == 0 {
		o.Hint(b, "EMPTY.rule_grep")
		return
	}
	b.line("%s", o.line("RULE.results"))
	first := ""
	titles := o.titles()
	for _, h := range hits {
		key := keys[h.Ref]
		if key == "" {
			key = h.Ref
		}
		cmd := ruleCommand(o.Request.Game, key)
		if cmd == "" {
			continue
		}
		if first == "" {
			first = cmd
		}
		title := o.hitTitle(h, titles)
		b.line("  %s | %s", key, title)
	}
	if first != "" {
		b.line("%s", o.line("RULE.first"))
		b.line("  %s", o.ruleLink(first))
	}
}

// Quote a sentence from the cited entry. Prefer the player's chosen
// caption when the rule mentions it. Do not infer a cause from the board.
func explanation(d wire.RuleData, caption string) string {
	for _, r := range d.Rulings {
		if r.Decision != nil && d.Entry.Ref == r.Game+":rulings#"+r.ID {
			return *r.Decision
		}
	}
	text := strings.Join(strings.Fields(ruleBody(d.Entry)), " ")
	if caption == "" {
		if title := strings.Fields(d.Entry.Title); len(title) > 0 && len(title[0]) > 3 {
			caption = title[0]
		}
	}
	first, _, _ := strings.Cut(text, ". ")
	if len(first) < len(text) {
		first += "."
	}
	if caption != "" {
		for _, sentence := range strings.SplitAfter(text, ". ") {
			if strings.Contains(strings.ToLower(sentence), strings.ToLower(caption)) {
				return strings.TrimSpace(sentence)
			}
		}
	}
	return first
}

func (o Output) reason(b *page, d wire.RuleData, caption string, interactive bool) {
	if !o.chineseReading(b, d) {
		o.bookLanguage(b, d)
	}
	if d.Entry.Ref == trialRule {
		// The one-sentence trial explanation fits an 80-column terminal.
		b.line("%s", o.trial().reason)
	} else {
		b.paragraph(explanation(d, caption))
	}
	o.rulings(b, d.Rulings)
	if interactive {
		b.line("%s", o.line("RULE.more"))
		return
	}
	if cmd := ruleCommand(o.bookFor(d.Entry.Ref), d.Entry.Ref); cmd != "" {
		b.line("  %s", o.ruleLink(cmd))
	}
}

func (o Output) titles() map[string]string {
	if o.Lang != "zh" || o.Catalog == nil {
		return nil
	}
	return o.Catalog.Titles(o.bookRoot, o.Request.Game)
}

func (o Output) bilingual(title, original string) string {
	if title == "" {
		return original
	}
	if !o.Plain && title != original {
		return title + " / " + original
	}
	return title
}

func (o Output) hitTitle(h wire.Hit, titles map[string]string) string {
	if h.Ref == trialRule {
		return o.bilingual(o.trial().title, h.Title)
	}
	return o.bilingual(titles[h.Ref], h.Title)
}

func (o Output) heading(e wire.Entry) string {
	if o.Lang != "zh" {
		return e.Title
	}
	if e.Ref == trialRule {
		return o.bilingual(o.trial().title, e.Title)
	}
	if o.Catalog == nil {
		return e.Title
	}
	title, _ := o.Catalog.Explanation(o.bookRoot, e)
	return o.bilingual(title, e.Title)
}

// A technical report retains the original labels after the local titles.
// Work on copies so no later consumer sees modified entries or hits.
func (o Output) detailedTitles(data wire.Data) wire.Data {
	if o.Lang != "zh" {
		return data
	}
	switch d := data.(type) {
	case wire.RuleData:
		// The built-in trial has no translation file. Its single-entry
		// technical report is the original fixture in both languages.
		if d.Entry.Ref == trialRule {
			return data
		}
		d.Entry.Title = o.heading(d.Entry)
		d.Errata = slices.Clone(d.Errata)
		d.FAQ = slices.Clone(d.FAQ)
		for _, entries := range [][]wire.Entry{d.Errata, d.FAQ} {
			for i, e := range entries {
				entries[i].Title = o.heading(e)
			}
		}
		return d
	case wire.GrepData:
		titles := o.titles()
		d.Hits = slices.Clone(d.Hits)
		for i, h := range d.Hits {
			d.Hits[i].Title = o.hitTitle(h, titles)
		}
		return d
	}
	return data
}

func (o Output) ruleFooter(b *page, entry wire.Entry, passage string) {
	game := strings.ToLower(o.bookFor(entry.Ref))
	if !wire.ValidID(game) || game == "bge" {
		return
	}
	var next, part, mention string
	if o.Catalog != nil && entry.Ref != trialRule {
		for _, line := range o.Catalog.ShortForms(o.bookRoot, game, o.Lang, passage) {
			b.line("%s", line)
		}
		next, part, mention = o.Catalog.Navigation(o.bookRoot, entry)
	}
	seen := map[string]bool{}
	for _, link := range []struct{ label, key string }{{"RULE.next", next}, {"RULE.part", part}, {"RULE.mention", mention}} {
		cmd := ruleCommand(game, link.key)
		if cmd != "" && !seen[cmd] {
			b.line("%s  %s", o.line(link.label), o.ruleLink(cmd))
			seen[cmd] = true
		}
	}
	if len(seen) == 0 && o.bookRoot != "" {
		b.line("%s  %s", o.line("RULE.index"), o.ruleLink("bge rule "+game))
	}
}
