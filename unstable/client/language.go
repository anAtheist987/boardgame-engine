package client

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

// Accept regional tags and POSIX locale names. Never use an environment
// value as a file name or echo it into a message.
func language(tag string) string {
	tag = strings.ToLower(strings.TrimSpace(tag))
	tag, _, _ = strings.Cut(tag, ".")
	tag, _, _ = strings.Cut(tag, "@")
	tag = strings.ReplaceAll(tag, "_", "-")
	base, rest, regional := strings.Cut(tag, "-")
	if base != "zh" && base != "en" || regional && rest == "" {
		return ""
	}
	for _, part := range strings.Split(tag, "-") {
		if part == "" {
			return ""
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
				return ""
			}
		}
	}
	return base
}

func languagePath() string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return ""
	}
	return filepath.Join(home, ".bge", "lang")
}

func savedLanguage() string {
	path := languagePath()
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 65))
	if err != nil || len(raw) > 64 {
		return ""
	}
	// Accept regional tags, but not encoding suffixes or arbitrary
	// trailing data from a damaged file.
	value := strings.TrimSpace(string(raw))
	if strings.ContainsAny(value, ".@") {
		return ""
	}
	return language(value)
}

// A preference is written only by an explicit lang command. Rename a
// complete private file so an interrupted write leaves the old choice.
func saveLanguage(lang string) bool {
	path := languagePath()
	if path == "" {
		return false
	}
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0700) != nil {
		return false
	}
	file, err := os.CreateTemp(dir, ".lang-")
	if err != nil {
		return false
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(lang + "\n")
	if file.Close() != nil || err != nil {
		return false
	}
	return os.Rename(file.Name(), path) == nil
}

func preferredLanguage(system func() string) string {
	if lang := language(os.Getenv("BGE_LANG")); lang != "" {
		return lang
	}
	if lang := savedLanguage(); lang != "" {
		return lang
	}
	if lang := language(system()); lang != "" {
		return lang
	}
	return "en"
}

// Language is separate from parsing. A read, a failed parse and a
// one-off --lang override never modify the preference.
func (o Output) Language(out io.Writer, choice string) int {
	key := "LANG.current"
	code := wire.ExitOK
	if choice != "" {
		lang := language(choice)
		switch {
		case lang == "":
			key, code = "LANG.bad", wire.ExitUsage
		case !saveLanguage(lang):
			key, code = "LANG.failed", wire.ExitInternal
		default:
			o.Lang, key = lang, "LANG.saved"
		}
	}
	text := screenLines(o.Lang, key, "LANG.choices")
	if os.Getenv("BGE_LANG") != "" {
		text += o.line("LANG.override") + "\n"
	}
	return writeResult(out, []byte(text), code)
}
