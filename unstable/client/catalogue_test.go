package client

import (
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/client/messages"
)

func TestCatalogue(t *testing.T) {
	for _, lang := range []string{"en", "zh", "extra"} {
		raw, err := os.ReadFile("messages/" + lang + ".json")
		var entries map[string]messages.Text
		if err != nil || json.Unmarshal(raw, &entries) != nil {
			t.Fatal("invalid catalogue", lang)
		}
		for key, m := range entries {
			if strings.TrimSpace(m.What) == "" || len(m.Next) == 0 {
				t.Errorf("%s/%s incomplete", lang, key)
			}
			for _, line := range m.Next {
				if strings.TrimSpace(line) == "" {
					t.Errorf("%s/%s empty step", lang, key)
				}
			}
			fields := map[string]string{"game": "demo", "match": "m1", "seat": "A", "command": "view", "requested_match": "m1", "requested_seat": "A"}
			tr := messages.Lookup(lang, key, fields)
			for _, line := range append([]string{tr.What, tr.Why}, tr.Next...) {
				if strings.ContainsAny(line, "{}") {
					t.Errorf("%s/%s unfilled field in %s", lang, key, line)
				}
				cmd, found := strings.CutPrefix(line, "bge ")
				if !found {
					continue
				}
				_, args, ok := Options(strings.Fields(cmd), io.Discard)
				if !ok || len(args) == 0 {
					t.Errorf("%s invalid options %s", key, line)
					continue
				}
				// Process commands are exercised against the actual dispatcher
				// by TestCatalogueProcesses in cmd/bge.
				if args[0] == "play" || args[0] == "operator" || args[0] == "turn" || args[0] == "serve" {
					continue
				}
				if _, code := Parse(args, strings.NewReader("")); code != "" {
					t.Errorf("%s cannot parse %s", key, line)
				}
			}
		}
	}
}

func TestCatalogueSources(t *testing.T) {
	// Scan only the packages that issue these failures. F1 groups some
	// game codes under a common key. Missing codes cannot use GAME here.
	source := regexp.MustCompile(`(?:\b(?:Failure|Reject)\(|\b[Cc]ode\s*(?:=|:)\s*)"([A-Z][A-Z0-9_]+)"`)
	// Only the wire table uses positional code literals. A general
	// slice of upper-case names can also be a game's list of books.
	protocol := regexp.MustCompile(`\{\s*"([A-Z][A-Z0-9_]+)",\s*Exit[A-Za-z]+`)
	situation := regexp.MustCompile(`"([A-Z][A-Z_]*\.[a-z][a-z_]+)"`)
	raw, err := os.ReadFile("messages/en.json")
	var entries map[string]messages.Text
	if err != nil || json.Unmarshal(raw, &entries) != nil {
		t.Fatal("catalogue")
	}
	raw, err = os.ReadFile("messages/extra.json")
	if err != nil || json.Unmarshal(raw, &entries) != nil {
		t.Fatal("client catalogue")
	}
	raw, err = os.ReadFile("messages/screen.en.json")
	var lines map[string]string
	if err != nil || json.Unmarshal(raw, &lines) != nil {
		t.Fatal("screen catalogue")
	}
	raw, err = os.ReadFile("messages/new_keys.json")
	var drafts struct {
		Lines      map[string]struct{ En, Zh string }
		Situations map[string]struct{ En, Zh messages.Text }
	}
	if err != nil || json.Unmarshal(raw, &drafts) != nil {
		t.Fatal("language drafts")
	}
	for key, pair := range drafts.Lines {
		if _, exists := lines[key]; exists || pair.Zh == "" {
			t.Errorf("duplicate or untranslated line %s", key)
		}
		lines[key] = pair.En
	}
	for key, pair := range drafts.Situations {
		entries[key] = pair.En
	}
	for key, line := range lines {
		if _, exists := entries[key]; exists || strings.TrimSpace(line) == "" {
			t.Errorf("duplicate or empty screen line %s", key)
		}
		entries[key] = messages.Text{What: line}
	}
	dirs := []string{"kernel/wire/errors.go", "bgecmd", "unstable/client", "unstable/host", "unstable/table", "unstable/lookup", "seat/turn", "seat/pilot", "seat/operator", "seat/launcher", "examples/demo"}
	for _, dir := range dirs {
		err := filepath.WalkDir(filepath.Join("../..", dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			matches := source.FindAllSubmatch(b, -1)
			if dir == "kernel/wire/errors.go" {
				matches = append(matches, protocol.FindAllSubmatch(b, -1)...)
			}
			for _, m := range matches {
				code := string(m[1])
				if code == "OK" {
					continue
				}
				if !messages.Known(code) {
					t.Errorf("%s missing code %s", path, code)
				}
			}
			if dir == "unstable/client" || dir == "bgecmd" {
				for _, m := range situation.FindAllSubmatch(b, -1) {
					if _, ok := entries[string(m[1])]; !ok && string(m[1]) != "DEMO.scenario" && string(m[1]) != "HELP.hosted" {
						t.Errorf("%s missing key %s", path, m[1])
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestPresentationOnly(t *testing.T) {
	r := wire.Failure("STALE_BASIS")
	o := Output{JSON: true, Request: wire.Request{Match: "demo", Seat: "A"}}
	got := o.guided(r, "")
	if len(got.Reject.Fix) == 0 || len(r.Reject.Fix) != 0 || got.Reject.Message != r.Reject.Message {
		t.Fatal("client fix mutated the wire response")
	}
	r.Reject.Fix = []string{"keep"}
	if o.guided(r, "").Reject.Fix[0] != "keep" {
		t.Fatal("provider fix replaced")
	}
	t.Setenv("BGE_LANG", "zh")
	opts, _, ok := Options([]string{"view", "--lang", "en", "--json"}, io.Discard)
	if !ok || opts.Lang != "en" || !opts.JSON || opts.Human {
		t.Fatal("explicit language and format")
	}
	opts, _, ok = Options([]string{"view"}, io.Discard)
	if !ok || opts.Lang != "zh" || opts.JSON || opts.Human {
		t.Fatal("pipe or language default")
	}
}
