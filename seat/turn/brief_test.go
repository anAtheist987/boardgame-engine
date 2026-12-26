package turn

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bge.invalid/engine/examples/demo"
)

func TestMatches(t *testing.T) {
	text := "transit.ship choice=option.249 (11 regular, 0 starred, 0 advisors to habbanya_sietch sector_16)"
	for _, c := range []struct {
		words []string
		want  bool
	}{
		{[]string{"11 regular", "habbanya_sietch"}, true},
		{[]string{"HABBANYA sietch", "sector 16"}, true},
		{[]string{"1 regular"}, false}, // not part of 11
		{[]string{"sietch_tabr"}, false},
		{[]string{"to sietch"}, false},
		{[]string{"habbanya", "arrakeen"}, false},
		{[]string{" "}, false},
	} {
		if matches(text, c.words) != c.want {
			t.Error(c.words)
		}
	}
}

func TestNotes(t *testing.T) {
	f := setup(t, demo.Factory(), "A")["A"]
	dir := t.TempDir()
	run := func(ok bool, args ...string) string {
		out, code := ask(t, f.delegate, "A", dir, 0, args...)
		if (code == 0) != ok {
			t.Fatal(args, code, out)
		}
		return out
	}
	has(t, run(true, "note", "hold", "the pass"), "1. hold the pass")
	run(true, "note", "ally with Fremen")
	has(t, run(true), "Your notes:", "2. ally with Fremen", "decide ")
	if out := run(true); strings.Contains(out, "Your notes:") {
		t.Fatal("repeated the notes inside one phase")
	}
	if out := run(true, "note", "drop", "1"); strings.Contains(out, "pass") || !strings.Contains(out, "1. ally") {
		t.Fatal(out)
	}
	run(false, "note", strings.Repeat("x", noteRunes+1))
	run(false, "note", "drop", "9")
	for range noteCount - 1 {
		run(true, "note", "more")
	}
	run(false, "note", "one too many")
	// A takeover clears what was offered, not the seat's own notes.
	q := request("table", "A")
	q.Op, q.CommandID, q.Input = "activity", "takeover_command_02", "touch"
	must(t, f.principal, q)
	run(false, "do", "1")
	raw, err := os.ReadFile(filepath.Join(dir, MemoryName))
	if err != nil || !strings.Contains(string(raw), "ally with Fremen") {
		t.Fatal("lost the notes")
	}
}
