package client

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/client/messages"
)

// Only the built-in, in-memory book. A buffer deliberately has no terminal
// defaults. Parse the displayed commands only after matching known examples.
func demoBook(t *testing.T, cmd string, exit int) string {
	t.Helper()
	var out bytes.Buffer
	o, args, ok := Options(strings.Fields(strings.TrimPrefix(cmd, "bge ")), &out)
	inv, code := o.Parse(args, nil)
	if !ok || code != "" || inv.Request.Cmd != "rule" || inv.Request.Game != "demo" {
		t.Fatalf("invalid demo command %q: %s", cmd, code)
	}
	o.Request = inv.Request
	if got := o.Book(&out, ".", inv.Contents); got != exit {
		t.Fatalf("%s: exit %d, want %d: %s", cmd, got, exit, &out)
	}
	return out.String()
}

func TestRuleHumanCopy(t *testing.T) {
	const index = "bge rule demo --human"
	const entry = "bge rule demo 1 --human"
	const grep = "bge rule demo --grep Finish --human"
	command := regexp.MustCompile(`bge rule [a-zA-Z0-9 -]+`)
	for _, lang := range []string{"en", "zh"} {
		t.Run(lang, func(t *testing.T) {
			t.Setenv("BGE_LANG", lang)
			for _, tc := range []struct {
				cmd  string
				exit int
				want []string
			}{
				{index, 0, []string{entry}},
				{entry, 0, []string{index}},
				{grep, 0, []string{entry}},
				{"bge rule demo --grep absent --human", 0, []string{index, grep}},
				{"bge rule demo 999 --human", 2, []string{index, grep}},
				{"bge rule demo --regex --grep [ --human", 5, []string{index, grep}},
			} {
				out := demoBook(t, tc.cmd, tc.exit)
				commands := command.FindAllString(out, -1)
				if len(commands) != len(tc.want) {
					t.Errorf("%s: %s", tc.cmd, out)
					continue
				}
				for i, want := range tc.want {
					copied := strings.TrimSpace(commands[i])
					if copied != want {
						t.Errorf("%s: got %q, want %q", tc.cmd, copied, want)
						continue
					}
					got := demoBook(t, copied, 0)
					if strings.HasPrefix(got, "{") || !strings.Contains(got, trial[lang].title) {
						t.Errorf("%s lost %s human output: %s", copied, lang, got)
					}
				}
			}
		})
	}
}

func TestRuleHumanWhy(t *testing.T) {
	for _, lang := range []string{"en", "zh"} {
		t.Run(lang, func(t *testing.T) {
			t.Setenv("BGE_LANG", lang)
			o := Output{Human: true, Plain: true, Lang: lang, Command: "why", Request: wire.Request{Cmd: "why"}}
			var b page
			o.reason(&b, wire.RuleData{Entry: wire.Entry{Ref: trialRule}}, "", false)
			read := func(wire.Request) wire.Response {
				event := wire.VisibleEvent{Kind: "ended", RuleRef: wire.Refs{trialRule}}
				return success(2, wire.LogData{Events: []wire.StreamEvent{{EventID: 2, Event: event}}})
			}
			if !o.eventReason(&b, wire.Request{EventID: 2}, read, false) {
				t.Fatal("missing event explanation")
			}
			const cmd = "bge rule demo DEMO:rules#1 --human"
			if strings.Count(b.String(), cmd+"\n") != 2 || !strings.Contains(demoBook(t, cmd, 0), trial[lang].title) {
				t.Error(b.String())
			}
			b.Reset()
			if o.Write(&b, wire.Failure("UNKNOWN_REF"), "") != 2 || !strings.HasSuffix(b.String(), "  bge rule demo 1 --human\n  bge rule demo --human\n") {
				t.Error(b.String())
			}
			b.Reset()
			o.reason(&b, wire.RuleData{Entry: wire.Entry{Ref: trialRule}}, "", true)
			if !o.eventReason(&b, wire.Request{EventID: 2}, read, true) || strings.Contains(b.String(), "bge rule") || strings.Count(b.String(), o.line("RULE.more")) != 2 {
				t.Error(b.String())
			}
		})
	}
}

func TestRuleHumanSelectors(t *testing.T) {
	if got := ruleCommand("DEMO", trialRule); got != "bge rule demo DEMO:rules#1" {
		t.Errorf("expected bare command, got %q", got)
	}
	for _, bad := range []string{"", "--human", "1 --json", "1|more", "1;other", "1\nnext"} {
		if ruleCommand("demo", bad) != "" || ruleCommand(bad, "1") != "" {
			t.Errorf("unsafe selector %q", bad)
		}
	}
	o := Output{Human: true, Plain: true, Lang: "en", Command: "rule", Request: wire.Request{Cmd: "rule", Game: "demo"}}
	r := wire.Failure("UNKNOWN_REF")
	r.Reject.Fix = []string{"bge rule demo 1 --human", `bge rule demo --grep "two words"`, "bge --help"}
	want := "  " + strings.Join(r.Reject.Fix, "\n  ") + "\n"
	var out bytes.Buffer
	if o.Write(&out, r, "") != 2 || !strings.HasSuffix(out.String(), want) {
		t.Fatal(out.String())
	}
}

type ruleLibraryFixture struct{ Catalog }

func (ruleLibraryFixture) Installed(root, lang string, details bool) map[string]string {
	return map[string]string{"sample": "Sample", "bad;id": "Unsafe"}
}

func (ruleLibraryFixture) Names(query, lang string, details bool) map[string]string {
	if query == "trial" {
		return map[string]string{"demo": "Demo", "sample": "Sample", "bad;id": "Unsafe"}
	}
	return nil
}

func (ruleLibraryFixture) Missing(root, game string, contents bool) string {
	if game == "partial" {
		return "sample.json"
	}
	return ""
}

func (ruleLibraryFixture) Message(string, string, map[string]string) (messages.Text, bool) {
	return messages.Text{}, false
}

func TestRuleHumanLibrary(t *testing.T) {
	for _, lang := range []string{"en", "zh"} {
		t.Run(lang, func(t *testing.T) {
			t.Setenv("BGE_LANG", lang)
			// An empty root prevents any access to installed books.
			render := func(cmd string, exit int) string {
				t.Helper()
				var out bytes.Buffer
				o, args, ok := Options(strings.Fields(cmd), &out)
				o.Catalog = ruleLibraryFixture{}
				inv, code := o.Parse(args, nil)
				if !ok || code != "" {
					t.Fatalf("%s: %s", cmd, code)
				}
				if inv.Help != "" && exit == 0 {
					return inv.Help
				}
				o.Request = inv.Request
				if got := o.Book(&out, "", inv.Contents); got != exit {
					t.Fatalf("%s: exit %d, want %d", cmd, got, exit)
				}
				return out.String()
			}
			for _, mode := range []string{"--human", "--details"} {
				suffix := " --human"
				name := messages.Line(lang, "RULE.trial")
				if mode == "--details" {
					suffix = ""
					if lang == "zh" {
						name += " / " + messages.Line("en", "RULE.trial")
					}
				}
				links := "  |  bge rule demo" + suffix + "\n  Sample  |  bge rule sample" + suffix + "\n"
				if got := render("rule "+mode, 0); got != messages.Line(lang, "RULE.library")+"\n  "+name+links {
					t.Errorf("%s library: %q", mode, got)
				}
				picker := messages.Line(lang, "RULE.choose_book") + "\n"
				if mode == "--details" {
					// The technical report has always shown the raw catalog row.
					picker += "  Unsafe  |  bge rule bad;id\n"
				}
				if got := render("rule trial "+mode, 0); got != picker+"  Demo"+links {
					t.Errorf("%s picker: %q", mode, got)
				}
				if got := render("rule unknown "+mode, 1); !strings.HasSuffix(got, "  bge rule demo"+suffix+"\n") {
					t.Errorf("%s unknown: %q", mode, got)
				}
			}
			if got := render("rule partial --human", 1); !strings.HasSuffix(got, "\n  bge rule --human\n") {
				t.Errorf("missing file: %q", got)
			}
			o := Output{Human: true, Plain: true, Lang: lang, Command: "rule", Request: wire.Request{Cmd: "rule", Game: "unknown"}}
			var out bytes.Buffer
			if o.Write(&out, wire.Failure("UNSUPPORTED"), "") != 2 || !strings.HasSuffix(out.String(), "  bge rule demo 1 --human\n  bge rule demo --human\n") {
				t.Errorf("unsupported title: %q", out.String())
			}
			for _, flag := range []string{"", " --json"} {
				want := `{"books":[{"command":"bge rule demo","game":"demo","name":"` + messages.Line(lang, "RULE.trial") + `"},{"command":"bge rule sample","game":"sample","name":"Sample"}]}` + "\n"
				if got := render("rule"+flag, 0); got != want {
					t.Errorf("library packet: %q", got)
				}
				r := wire.Failure("RULES_PINNED")
				if flag != "" {
					r.Reject.Fix = messages.Program(lang, "RULES_PINNED.rule_missing_ledger", map[string]string{"game": "unknown"}).Next
				}
				packet, err := wire.Canonical(r)
				if got := render("rule unknown"+flag, 1); err != nil || got != string(packet)+"\n" {
					t.Errorf("unknown packet: %q", got)
				}
			}
		})
	}
}

func TestRuleHumanModes(t *testing.T) {
	for _, lang := range []string{"en", "zh"} {
		t.Setenv("BGE_LANG", lang)
		for _, flag := range []string{"", " --json"} {
			r := wire.Failure("UNKNOWN_REF")
			if flag != "" {
				r.Reject.Fix = []string{"bge rule demo", "bge rule DEMO --grep Finish"}
			}
			want, err := wire.Canonical(r)
			if got := demoBook(t, "bge rule demo 999"+flag, 2); err != nil || got != string(want)+"\n" {
				t.Fatalf("changed machine rejection: %s", got)
			}
			r = wire.Response{V: wire.Version, OK: true, Data: wire.GrepData{Hits: []wire.Hit{{Ref: trialRule, Title: "Finish the demo"}}}}
			want, err = wire.Canonical(r)
			if got := demoBook(t, "bge rule demo --grep Finish"+flag, 0); err != nil || got != string(want)+"\n" {
				t.Fatalf("changed machine hits: %s", got)
			}
		}
		if got := demoBook(t, "bge rule demo --details", 0); strings.Contains(got, "--human") {
			t.Fatal(got)
		}
	}
}
