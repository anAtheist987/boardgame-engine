package client

import (
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/client/messages"
)

// The built-in DEMO index has no input files. A composed client may also
// supply its own miss text, even one identical to the original translation.
type searchCopyCatalog struct {
	Catalog
	override bool
	calls    int
}

func (searchCopyCatalog) Search(string, string, string, string) ([]wire.Hit, []string) {
	return nil, nil
}

func (c *searchCopyCatalog) Message(lang, key string, fields map[string]string) (messages.Text, bool) {
	c.calls++
	if !c.override || key != "EMPTY.rule_grep" {
		return messages.Text{}, false
	}
	text := messages.Lookup(lang, key, fields)
	text.Next = []string{"bge rule demo 1"}
	return text, true
}

func searchCopyOutput(query string) Output {
	return Output{Human: true, Plain: true, Lang: "zh", Command: "rule",
		Request: wire.Request{V: 1, Cmd: "rule", Game: "demo", Grep: &query}}
}

func searchCopyBook(t *testing.T, o Output, root string) string {
	t.Helper()
	var out strings.Builder
	if code := o.Book(&out, root, false); code != wire.ExitOK {
		t.Fatalf("book exit %d", code)
	}
	return out.String()
}

const searchCopySteps = "bge rule demo --human\nbge rule demo --grep Finish --human\n"

func TestPublicSearchCopy(t *testing.T) {
	for _, tc := range []struct {
		name, root string
		catalog    Catalog
	}{
		{"builtin", "", nil},
		{"composed", ".", &searchCopyCatalog{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := searchCopyOutput(trial["zh"].title)
			o.Catalog = tc.catalog
			want := "在 demo 规则书里没搜到匹配的内容。试试规则原文里的词，或先看目录。\n" + searchCopySteps
			if got := searchCopyBook(t, o, tc.root); got != want {
				t.Errorf("public search miss: got %q, want %q", got, want)
			}
			if c, ok := tc.catalog.(*searchCopyCatalog); ok && c.calls != 1 {
				t.Errorf("catalog message calls = %d, want 1", c.calls)
			}
		})
	}
}

func TestPublicSearchCopyBoundaries(t *testing.T) {
	o := searchCopyOutput(trial["zh"].title)
	empty := wire.Response{V: 1, OK: true, Data: wire.GrepData{Hits: []wire.Hit{}},
		Next: []string{}, Now: wire.Now{Yours: []string{}, WaitingOn: []string{}, Where: []string{}}}
	const old = "在 demo 规则书里没搜到匹配的内容。 可以换个更简短的关键词再搜，或者直接翻开整本目录。\n"
	t.Run("seat-renderer", func(t *testing.T) {
		// A reply reaching Write and an offline Book can both have an empty root.
		var out strings.Builder
		if o.Write(&out, empty, "") != wire.ExitOK || !strings.HasPrefix(out.String(), old) {
			t.Errorf("changed seat copy: %q", out.String())
		}
	})
	t.Run("title", func(t *testing.T) {
		title := o
		c := &searchCopyCatalog{override: true}
		title.Catalog = c
		if got := searchCopyBook(t, title, ""); got != old+"bge rule demo 1\n" {
			t.Errorf("changed title advice: %q", got)
		}
		if c.calls != 1 {
			t.Errorf("title message calls = %d, want 1", c.calls)
		}
	})
	t.Run("details", func(t *testing.T) {
		details := o
		details.Plain = false
		if got := searchCopyBook(t, details, ""); got != old+"bge rule demo\nbge rule DEMO --grep Finish\n" {
			t.Errorf("changed details: %q", got)
		}
	})
	t.Run("english", func(t *testing.T) {
		en := o
		en.Lang = "en"
		want := "No rules in demo matched that search. Try a simpler word, or list all rules in the book.\n" + searchCopySteps
		if got := searchCopyBook(t, en, ""); got != want {
			t.Errorf("changed English: %q", got)
		}
	})
	t.Run("hit", func(t *testing.T) {
		hit := searchCopyOutput("Finish")
		want := "匹配的规则\n  1 | 结束试玩\n打开第一条匹配结果：\n  bge rule demo 1 --human\n"
		if got := searchCopyBook(t, hit, ""); got != want {
			t.Errorf("changed hit: %q", got)
		}
	})
	for _, mode := range []string{"pipe", "json"} {
		t.Run(mode, func(t *testing.T) {
			program := o
			program.Human, program.JSON = false, mode == "json"
			raw, err := wire.Canonical(empty)
			if got := searchCopyBook(t, program, ""); err != nil || got != string(raw)+"\n" {
				t.Errorf("changed program reply: %q", got)
			}
		})
	}
}
