package engine_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Check all platforms and tagged fixtures too, so a build tag cannot hide a
// new dependency. The allowlist pins each exception to a file, line and text.
var vocabulary = regexp.MustCompile(`(?i:dune|fremen|atreides|harkonnen|bene[_ ]gesserit|spacing[_ ]guild|arrakis|karama|sandworm|spice|traitor|hapsburg|protestant|papacy|ottoman|luther|war[ _]room|here[ _]i[ _]stand|hegemony|next[ _]war|virgin[ _]queen|journeys[ _]in[ _]middle|arkham[ _]horror|d-day at omaha|wr_lab)|\b(HIS|WR|DDOB|HEG|NW|VQ|JIME|NLG|AH3E|USSR|GBR|JPN|ITA|GER|CHN)\b`)

func TestTitles(t *testing.T) {
	raw, err := os.ReadFile("titles.allow")
	if err != nil {
		t.Fatal(err)
	}
	// Scan the paired fixtures, docs and inactive sources too. Include saved
	// lowercase IDs and project-specific transport dependencies.
	pairedVocabulary := regexp.MustCompile(`\b(his|wr|imperium|htspair|bge-hts|nativeaudit|pairv2|returncheck)\b|/(?:root|srv)/bge/|docs/swarm/`)
	var want, got []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		site, stage, ok := strings.Cut(line, " | ")
		if !ok || !strings.HasPrefix(stage, "Stage ") {
			t.Fatal("missing removal stage", line)
		}
		want = append(want, site)
	}
	if len(want) > 9 {
		t.Fatal("title allowance grew")
	}
	err = filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		path = filepath.ToSlash(path)
		source := strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go")
		if d.IsDir() || (!source && !ported(path)) {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			paired := strings.HasPrefix(path, "gate/paired/") || strings.HasPrefix(path, "gate/stream/") || strings.HasPrefix(path, "gate/trace/")
			if vocabulary.MatchString(line) || paired && pairedVocabulary.MatchString(line) {
				got = append(got, fmt.Sprintf("%s:%d %s", filepath.ToSlash(path), i+1, strings.TrimSpace(line)))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("review engine title sites:\n%s", strings.Join(got, "\n"))
	}
	for _, s := range []string{"DUNE", "HIS", "WR", "DDOB", "HEG", "NW", "VQ", "JIME", "NLG", "AH3E", "Fremen"} {
		if !vocabulary.MatchString(s) {
			t.Errorf("missed %s", s)
		}
	}
	for _, s := range []string{"/root/bge/", "/srv/bge/"} {
		if !pairedVocabulary.MatchString(s) {
			t.Errorf("missed private root %s", s)
		}
	}
}
