//go:build !windows

package client

import "testing"

func TestSystemLanguage(t *testing.T) {
	for _, tc := range []struct{ all, msg, lang, want string }{
		{"", "", "", ""}, {"", "", "zh_TW.UTF-8", "zh"}, {"", "en_US", "zh_CN", "en"}, {"", "zh-Hant", "en_GB", "zh"},
		{"zh_CN.UTF-8", "en", "en", "zh"}, {"C", "zh", "zh", ""}, {"de_DE", "zh", "zh", ""},
	} {
		t.Setenv("LANG", tc.lang)
		t.Setenv("LC_MESSAGES", tc.msg)
		t.Setenv("LC_ALL", tc.all)
		if language(systemLanguage()) != tc.want {
			t.Fatal(tc, systemLanguage())
		}
	}
}
