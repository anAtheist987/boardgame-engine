// Package messages holds client copy. It never changes wire metadata.
package messages

import (
	"embed"
	"encoding/json"
	"strings"
)

//go:embed en.json zh.json extra.json screen.en.json screen.zh.json new_keys.json
var files embed.FS

type Text struct {
	What string   `json:"what"`
	Why  string   `json:"why"`
	Next []string `json:"next"`
}

func read(file string) map[string]Text {
	data, err := files.ReadFile(file)
	var entries map[string]Text
	if err != nil || json.Unmarshal(data, &entries) != nil {
		panic("invalid message catalogue")
	}
	return entries
}

// Only engine and trial entries from the reviewed catalogues belong here.
// Keep client-only additions separate so the source files can be refreshed.
var english, chinese = read("en.json"), read("zh.json")

// F6 drafts live separately so the reviewed catalogues stay byte-identical.
var drafts struct {
	Lines      map[string]struct{ En, Zh string }
	Situations map[string]struct{ En, Zh Text }
}

func init() {
	data, err := files.ReadFile("new_keys.json")
	if err != nil || json.Unmarshal(data, &drafts) != nil {
		panic("invalid language drafts")
	}
	for k, pair := range drafts.Lines {
		screenEN[k], screenZH[k] = pair.En, pair.Zh
	}
	for k, t := range read("extra.json") {
		if _, ok := english[k]; !ok {
			english[k] = t
		}
	}
	for k, pair := range drafts.Situations {
		english[k], chinese[k] = pair.En, pair.Zh
	}
}

// Lookup falls back per key. Fields come only from validated public IDs.
func Lookup(lang, key string, fields map[string]string) Text {
	return lookup(lang, key, fields, true)
}

// Program preserves the existing explicit JSON fixes. Screen drafts and
// automatically selected preferences are deliberately presentation-only.
func Program(lang, key string, fields map[string]string) Text {
	return lookup(lang, key, fields, false)
}

func lookup(lang, key string, fields map[string]string, screen bool) Text {
	if situation, ok := situations[key]; ok {
		key = situation
	}
	t, ok := english[key]
	if !ok {
		t = english["GAME"]
	}
	_, draft := drafts.Situations[key]
	if lang == "zh" && (screen || !draft) {
		if tr, ok := chinese[key]; ok {
			t = tr
		}
	}
	for _, id := range []string{"match", "seat", "game"} {
		if fields[id] == "" && strings.Contains(t.What+t.Why, "{"+id+"}") {
			fallback, _, _ := strings.Cut(key, ".")
			if _, ok := english[fallback]; !ok {
				fallback = "GAME"
			}
			t = english[fallback]
			if tr, ok := chinese[fallback]; screen && lang == "zh" && ok {
				t = tr
			}
			break
		}
	}
	return t.Expand(fields)
}

// Expand fills public fields identically for engine and title messages.
func (t Text) Expand(fields map[string]string) Text {
	expand := func(s string) string {
		for k, v := range fields {
			s = strings.ReplaceAll(s, "{"+k+"}", v)
		}
		return s
	}
	out := Text{What: expand(t.What), Why: expand(t.Why)}
	for _, s := range t.Next {
		// Never offer a half-filled command when an ID is unavailable.
		if strings.Contains(s, "{match}") && fields["match"] == "" || strings.Contains(s, "{seat}") && fields["seat"] == "" || strings.Contains(s, "{game}") && fields["game"] == "" {
			continue
		}
		out.Next = append(out.Next, expand(s))
	}
	if len(out.Next) == 0 {
		out.Next = []string{"bge --help"}
	}
	return out
}

// Known distinguishes a registered code from the generic game fallback.
func Known(code string) bool { _, ok := situations[code]; return ok }

// New screen lines are kept separate from the reviewed situations.
// Placeholder substitutions are simultaneous, including user-visible labels.
var screenEN, screenZH = readLines("screen.en.json"), readLines("screen.zh.json")

func readLines(name string) map[string]string {
	data, err := files.ReadFile(name)
	var result map[string]string
	if err != nil || json.Unmarshal(data, &result) != nil {
		panic("invalid screen messages")
	}
	return result
}

func Line(lang, key string, fields ...string) string {
	text := screenEN[key]
	if lang == "zh" && screenZH[key] != "" {
		text = screenZH[key]
	}
	if len(fields) == 0 {
		return text
	}
	return strings.NewReplacer(fields...).Replace(text)
}
