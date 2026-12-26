package bgecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"testing"

	"bge.invalid/engine/unstable/client"
	"bge.invalid/engine/unstable/client/messages"
)

// Cold-trial regression: copy human-facing rule examples from actual welcome
// and rule help, run them through a buffered pipe in both languages, require
// human output in the requested language, and verify bare piped JSON stays
// intact.
func TestTableHelpRuleExamples(t *testing.T) {
	ruleExample := regexp.MustCompile(`(?m)(?:^\s+|with |可运行 )(bge rule(?: (?:--[a-z-]+|demo|1|Finish))*)(?:\s*$|\s*[（(。\.])`)
	for _, lang := range []string{"en", "zh"} {
		t.Run(lang, func(t *testing.T) {
			freshShell(t)
			t.Setenv("BGE_LANG", lang)

			capture := func(cmd string) string {
				t.Helper()
				var buf bytes.Buffer
				if code := run(t.Context(), strings.Fields(cmd), nil, &buf); code != 0 {
					t.Fatalf("%s exit %d\n%s", cmd, code, buf.String())
				}
				return buf.String()
			}

			welcome := capture("")
			help := capture("--help")
			ruleHelp := capture("rule --help")
			sources := []string{welcome, help, ruleHelp}
			if lang == "zh" {
				sources = append(sources, capture("explain --help"))
			}

			if lang == "en" {
				if !strings.Contains(help, "Finish is a search term from the original English rules") {
					t.Fatalf("missing Finish search note in en --help:\n%s", help)
				}
			} else {
				if !strings.Contains(help, "Finish 是英文规则原文里的搜索词") {
					t.Fatalf("missing Finish search note in zh --help:\n%s", help)
				}
			}

			seen := map[string]bool{}
			var examples []string
			for _, src := range sources {
				for _, match := range ruleExample.FindAllStringSubmatch(src, -1) {
					cmd := strings.TrimSpace(match[1])
					if !seen[cmd] {
						seen[cmd] = true
						examples = append(examples, cmd)
					}
				}
			}

			for _, want := range []string{
				"bge rule demo --human",
				"bge rule demo 1 --human",
				"bge rule demo --grep Finish --human",
			} {
				if !seen[want] {
					t.Fatalf("missing human-facing example %q in help output (got %v)", want, examples)
				}
			}

			if lang == "en" && !seen["bge rule --human"] {
				t.Fatalf("missing %q in en rule --help (got %v)", "bge rule --human", examples)
			}

			for _, full := range examples {
				args := strings.TrimPrefix(full, "bge ")
				out := capture(args)
				if !strings.HasSuffix(full, " --human") {
					t.Fatalf("help example missing --human: %q", full)
				}
				if strings.HasPrefix(strings.TrimSpace(out), "{") {
					t.Fatalf("%s returned JSON instead of human output:\n%s", full, out)
				}
				if lang == "en" {
					if strings.Contains(out, "结束试玩") {
						t.Fatalf("%s leaked Chinese in en mode:\n%s", full, out)
					}
					if strings.HasPrefix(full, "bge rule demo") && !strings.Contains(out, "Finish the demo") {
						t.Fatalf("%s missing English demo rule title:\n%s", full, out)
					}
					if full == "bge rule --human" && !strings.Contains(out, messages.Line("en", "RULE.library")) {
						t.Fatalf("%s missing English library header:\n%s", full, out)
					}
				} else {
					if !strings.Contains(out, "结束试玩") && full != "bge rule --human" {
						t.Fatalf("%s missing Chinese demo rule title:\n%s", full, out)
					}
					if full == "bge rule --human" && !strings.Contains(out, messages.Line("zh", "RULE.library")) {
						t.Fatalf("%s missing Chinese library header:\n%s", full, out)
					}
				}

				bare := strings.TrimSuffix(args, " --human")
				piped := capture(bare)
				if !json.Valid([]byte(piped)) {
					t.Fatalf("bare %s did not return valid JSON:\n%s", bare, piped)
				}
				if strings.HasPrefix(bare, "rule demo") {
					if !strings.Contains(piped, "Finish the demo") || strings.Contains(piped, "结束试玩") {
						t.Fatalf("bare %s altered raw JSON data:\n%s", bare, piped)
					}
				}
			}
		})
	}
}

type helpTitleCatalog struct {
	client.Catalog
	names map[string]map[string]string
}

func (c helpTitleCatalog) Names(query, lang string, _ bool) map[string]string {
	if byLang, ok := c.names[query]; ok {
		if label := byLang[lang]; label != "" {
			return map[string]string{query: label}
		}
	}
	return map[string]string{}
}

func TestTableHelpDisplayTitle(t *testing.T) {
	noop := func(context.Context, client.Output, io.Reader, io.Writer) int { return 0 }
	cases := []struct {
		name    string
		catalog client.Catalog
		lang    string
		want    string
	}{
		{
			name:    "en_localized",
			catalog: helpTitleCatalog{names: map[string]map[string]string{"sample": {"en": "Sample Board Game", "zh": "示例桌游"}}},
			lang:    "en",
			want:    "Run bge start sample to play Sample Board Game.",
		},
		{
			name:    "zh_localized",
			catalog: helpTitleCatalog{names: map[string]map[string]string{"sample": {"en": "Sample Board Game", "zh": "示例桌游"}}},
			lang:    "zh",
			want:    "bge start sample 来试试《示例桌游》。",
		},
		{
			name:    "en_nil_catalog_fallback",
			catalog: nil,
			lang:    "en",
			want:    "Run bge start sample to play sample.",
		},
		{
			name:    "zh_nil_catalog_fallback",
			catalog: nil,
			lang:    "zh",
			want:    "bge start sample 来试试《sample》。",
		},
		{
			name:    "en_missing_entry_fallback",
			catalog: helpTitleCatalog{names: map[string]map[string]string{}},
			lang:    "en",
			want:    "Run bge start sample to play sample.",
		},
		{
			name:    "zh_missing_entry_fallback",
			catalog: helpTitleCatalog{names: map[string]map[string]string{}},
			lang:    "zh",
			want:    "bge start sample 来试试《sample》。",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			opts := Options{
				Catalog:  tc.catalog,
				Starters: map[string]Starter{"sample": noop},
			}
			opts.showOtherTitles(client.Output{Lang: tc.lang}, &buf)
			got := buf.String()
			if !strings.Contains(got, tc.want) {
				t.Fatalf("got %q, want substring %q", got, tc.want)
			}
		})
	}
}
