package client

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/client/messages"
)

func TestLanguageOrder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BGE_LANG", "")
	check := func(system, want string) {
		t.Helper()
		if got := preferredLanguage(func() string { return system }); got != want {
			t.Fatalf("system %q: got %s want %s", system, got, want)
		}
	}
	check("", "en")
	check("fr-FR", "en")
	for _, v := range []string{"zh", "zh-Hant-TW", "zh_CN.UTF-8", "ZH-hans", "zh-HK", "zh-SG"} {
		check(v, "zh")
	}
	if !saveLanguage("en") {
		t.Fatal("save en")
	}
	check("zh-CN", "en")
	if !saveLanguage("zh") {
		t.Fatal("save zh")
	}
	check("en_US", "zh")
	t.Setenv("BGE_LANG", "en-US")
	check("zh-TW", "en")
	for _, cmd := range []string{"--lang zh-Hans start demo", "start demo --lang=zh-HK", "rule demo 1 --lang zh_CN --human"} {
		o, _, ok := Options(strings.Fields(cmd), io.Discard)
		if !ok || o.Lang != "zh" {
			t.Fatal(cmd)
		}
	}
	t.Setenv("BGE_LANG", "zh-TW")
	if !saveLanguage("en") {
		t.Fatal("replace en")
	}
	check("en", "zh")
	t.Setenv("BGE_LANG", "")
	if err := os.WriteFile(languagePath(), []byte("zh-HK\n"), 0600); err != nil {
		t.Fatal(err)
	}
	check("en-US", "zh")
	for _, bad := range []string{"zz", "zh\nen", "zh\x00", "", strings.Repeat("x", 65), "zh.bad\x00"} {
		if err := os.WriteFile(filepath.Join(home, ".bge", "lang"), []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		check("zh-CN", "zh")
		check("en-US", "en")
		if data, err := os.ReadFile(languagePath()); err != nil || string(data) != bad {
			t.Fatal("read rewrote a damaged choice")
		}
	}
}

func TestBookLanguage(t *testing.T) {
	var b page
	notice := messages.Line("zh", "LANG.book")
	for _, lang := range []string{"en", "zh"} {
		for _, tc := range []struct {
			ref, text string
			english   bool
		}{
			{"BOOK:rules#1", "Pick a piece.", true}, {"BOOK:rules#2", "选择一个棋子。", false}, {trialRule, "This demo has one seat.", false},
		} {
			data := wire.RuleData{Entry: wire.Entry{Ref: tc.ref, Title: "Example", Text: tc.text}, FAQ: []wire.Entry{{Text: "Extra text."}}}
			b.Reset()
			Output{Lang: lang}.rulePage(&b, data)
			want := 0
			if lang == "zh" && tc.english {
				want = 1
				if !strings.HasPrefix(b.String(), notice+"\n") {
					t.Fatal(b.String())
				}
			}
			if strings.Count(b.String(), notice) != want || tc.ref != trialRule && !strings.Contains(b.String(), tc.text) {
				t.Fatal(b.String())
			}
		}
	}
}
