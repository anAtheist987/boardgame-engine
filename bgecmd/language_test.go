package bgecmd

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/client"
	"bge.invalid/engine/unstable/client/messages"
)

func TestLanguageCommands(t *testing.T) {
	freshShell(t)
	t.Setenv("BGE_LANG", "")
	home, _ := os.UserHomeDir()
	pref := filepath.Join(home, ".bge", "lang")
	call := func(want int, cmd string) string {
		t.Helper()
		var out bytes.Buffer
		if code := run(t.Context(), strings.Fields(cmd), strings.NewReader(""), &out); code != want {
			t.Fatalf("%s exit %d %q", cmd, code, out.String())
		}
		return out.String()
	}
	if !strings.Contains(call(0, "lang"), "bge lang zh") {
		t.Fatal("query")
	}
	if _, err := os.Stat(pref); !os.IsNotExist(err) {
		t.Fatal("query wrote a preference")
	}
	for _, lang := range []string{"en", "zh"} {
		if !strings.HasPrefix(call(0, "lang "+lang), messages.Line(lang, "LANG.saved")) {
			t.Fatal(lang)
		}
		raw, err := os.ReadFile(pref)
		if err != nil || string(raw) != lang+"\n" {
			t.Fatal("wrong saved value")
		}
		if !strings.Contains(call(0, "lang"), messages.Line(lang, "LANG.current")) {
			t.Fatal("query did not use preference")
		}
		for _, cmd := range []string{"", "--help", "help"} {
			got := call(0, cmd)
			if !strings.HasPrefix(got, client.Welcome(lang)) || strings.Count(got, messages.Line(lang, "LANG.switch")) != 1 {
				t.Fatal(cmd, got)
			}
		}
	}
	for _, cmd := range []string{"start --help", "lang --help", "rule --help", "play --help", "operator --help", "pilot --help", "turn --help", "view --help", "serve --replay --help", "explain --help"} {
		got := call(0, cmd)
		if !strings.HasPrefix(got, "用法") || strings.Contains(got, "Usage") {
			t.Fatalf("%s: %s", cmd, got)
		}
	}
	if got := call(0, "help developers"); !strings.Contains(got, "--json-stdin") || !strings.Contains(got, "其他指令") {
		t.Fatal(got)
	}
	for _, tc := range []struct{ cmd, term string }{
		{"operator", messages.Lookup("zh", "USAGE.operator_no_args", nil).What}, {"lang fr", "暂不支持"}, {"lang zh en", "请检查"}, {"--lang fr --help", "无法选择"}, {"start", "请检查"}, {"play", "对局名"}, {"invalid --human", "没认出"},
	} {
		if got := call(wire.ExitUsage, tc.cmd); !strings.Contains(got, tc.term) {
			t.Fatalf("%s: %s", tc.cmd, got)
		}
	}
	if got := call(0, "--lang en"); !strings.HasPrefix(got, client.Welcome("en")) {
		t.Fatal(got)
	}
	if got := call(0, "rule demo 1 --human"); !strings.Contains(got, "结束试玩") {
		t.Fatal(got)
	}
	if got := call(0, "rule demo --grep Finish --human"); !strings.Contains(got, "匹配的规则") {
		t.Fatal(got)
	}
	if got := call(0, "start demo"); !strings.Contains(got, "结束试玩") {
		t.Fatal(got)
	}
	t.Setenv("BGE_LANG", "en")
	if got := call(0, "lang"); !strings.HasPrefix(got, messages.Line("en", "LANG.current")) {
		t.Fatal(got)
	}
	if got := call(0, "lang zh"); !strings.Contains(got, "已将中文") {
		t.Fatal(got)
	}
	if got := call(0, "--lang=zh-Hant --help"); !strings.HasPrefix(got, client.Welcome("zh")) {
		t.Fatal(got)
	}
	raw, err := os.ReadFile(pref)
	if err != nil || string(raw) != "zh\n" {
		t.Fatal("unexpected write")
	}
}

func TestLanguageProgramBytes(t *testing.T) {
	freshShell(t)
	t.Setenv("BGE_LANG", "")
	invoke := func(cmd string) string {
		var out bytes.Buffer
		code := run(t.Context(), strings.Fields(cmd), strings.NewReader(`{"v":1,"cmd":"view","match":"m1","seat":"A"}`), &out)
		if code == wire.ExitInternal || out.Len() == 0 {
			t.Fatalf("%s: %v", cmd, code)
		}
		return out.String()
	}
	before := map[string]string{}
	for _, cmd := range []string{"view -m m1 -s A", "view --json-stdin", "view -m m1 -s A --json", "view -m m1 -s A --expand-first", "rule demo", "rule demo 1", "rule demo --grep Finish", "bad-command"} {
		before[cmd] = invoke(cmd)
	}
	invoke("lang zh")
	t.Setenv("LC_ALL", "zh_CN.UTF-8")
	for cmd, want := range before {
		if got := invoke(cmd); got != want {
			t.Errorf("%s bytes changed\n%s\n%s", cmd, want, got)
		}
	}
	raw, _ := wire.Canonical(wire.Failure("NOT_YOURS"))
	if before["view -m m1 -s A"] != string(raw)+"\n" {
		t.Fatal("unexpected pipe envelope")
	}
}

func TestTitleLanguage(t *testing.T) {
	freshShell(t)
	t.Setenv("BGE_LANG", "")
	if run(t.Context(), []string{"lang", "zh"}, nil, io.Discard) != 0 {
		t.Fatal("save")
	}
	var seen string
	opts := Options{Starters: map[string]Starter{"sample": func(_ context.Context, o client.Output, _ io.Reader, _ io.Writer) int { seen = o.Lang; return 0 }}}
	for _, tc := range []struct{ cmd, want string }{{"start sample", "zh"}, {"start sample --lang en", "en"}, {"--lang zh-CN start sample", "zh"}} {
		seen = ""
		if opts.Run(t.Context(), strings.Fields(tc.cmd), nil, io.Discard) != 0 || seen != tc.want {
			t.Fatal(tc, seen)
		}
	}
}
