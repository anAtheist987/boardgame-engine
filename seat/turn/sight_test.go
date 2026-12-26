package turn

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/wire"
)

func TestFirstSightMemory(t *testing.T) {
	f := setup(t, demo.Factory(), "A")["A"]
	c := ShellConfig{Match: "m1", Seat: "A", Dir: t.TempDir(), Lang: "en"}
	names := []string{"Amber", "Copper", "Mint", "Ochre", "Pearl", "Red", "Teal", "Amber"}
	c.Hooks.FirstSight = func(wire.View, string, string, []wire.Path, string) []string { return names }
	c.Hooks.Command = func(args []string, lang string) []string {
		name := args[1]
		if name == "alias" {
			name = "Amber"
		}
		return []string{name + " (5)", lang + " text for " + name}
	}
	run := func(args ...string) string {
		t.Helper()
		var out strings.Builder
		if code := Shell(t.Context(), f.delegate, c, args, &out); code != 0 {
			t.Fatal(code, out.String())
		}
		return out.String()
	}
	first := run()
	has(t, first, "new:\nAmber (5)\nen text for Amber", "card Teal")
	if strings.Count(first, "text for") != 6 {
		t.Fatal(first)
	}
	next := run()
	if strings.Count(next, "text for") != 1 || !strings.Contains(next, "text for Teal") {
		t.Fatal(next)
	}
	if strings.Contains(run(), "new:") {
		t.Fatal("repeated text")
	}
	names = []string{"Amber"}
	run("report")
	if !strings.Contains(run(), "text for Amber") {
		t.Fatal("report did not reset")
	}
	if err := os.Remove(filepath.Join(c.Dir, MemoryName)); err != nil {
		t.Fatal(err)
	}
	has(t, run(), "text for Amber")
	c.Dir = t.TempDir()
	if got := c.Lookup([]string{"card", "alias"}); !slices.Equal(got, []string{"Amber (5)", "en text for Amber"}) {
		t.Fatal(got)
	}
	if strings.Contains(run(), "text for Amber") {
		t.Fatal("offline card repeated")
	}
	c.Full = true
	has(t, run(), "text for Amber")
	c.Full = false
	c.Dir = t.TempDir()
	c.Hooks.Command = func(args []string, lang string) []string { return []string{args[1], strings.Repeat("字", 450)} }
	names = []string{"A", "B", "C"}
	_, footer, _ := strings.Cut(run(), "\nnew:\n")
	if utf8.RuneCountInString("new:\n"+footer) > cardChars || strings.Count(footer, "字") != 450 || !strings.Contains(footer, "card B\ncard C") {
		t.Fatal("footer exceeded limit or clipped text")
	}
}

func TestFirstSightNoHook(t *testing.T) {
	f := setup(t, demo.Factory(), "A")["A"]
	var outputs []string
	for _, hooks := range []Hooks{{}, {Match: func(wire.View) bool { return false }, FirstSight: func(wire.View, string, string, []wire.Path, string) []string { t.Fatal("wrong title"); return nil }}} {
		c := ShellConfig{Match: "m1", Seat: "A", Dir: t.TempDir(), Hooks: hooks}
		var out strings.Builder
		if Shell(t.Context(), f.delegate, c, nil, &out) != 0 {
			t.Fatal(out.String())
		}
		data, err := os.ReadFile(filepath.Join(c.Dir, MemoryName))
		if err != nil || strings.Contains(string(data), "explained") {
			t.Fatal("unexpected memory", err)
		}
		outputs = append(outputs, out.String()+string(data))
	}
	if outputs[0] != outputs[1] {
		t.Fatal("nonmatching title changed")
	}
}

// A branch with eight choices, each with two leaves, next to a branch
// with nine. Change the first menu between calls and capture the exact
// request at the write boundary, without teaching the fixture new rules.
func TestFirstSightNumbering(t *testing.T) {
	f := setup(t, demo.Factory(), "A")["A"]
	c := ShellConfig{Match: "m1", Seat: "A", Dir: t.TempDir()}
	c.Hooks.FirstSight = func(wire.View, string, string, []wire.Path, string) []string { return nil }
	var written *wire.Action
	prefix := "old"
	reads := 0
	call := func(ctx context.Context, q wire.Request) wire.Response {
		switch q.Cmd {
		case "expand":
			reads++
			n := wire.ActionNode{Completeness: "exact"}
			add := func(slot, id string, leaf bool) {
				n.Slot.Name = slot
				path := append(slices.Clone(q.Path), wire.Step{Name: slot, IDs: []string{id}})
				n.Options = append(n.Options, wire.Option{ID: id, Path: path, Leaf: leaf})
			}
			switch len(q.Path) {
			case 0:
				add("kind", "short", false)
				add("kind", "long", false)
			case 1:
				count := 8
				if q.Path[0].IDs[0] == "long" {
					count = 9
				}
				for i := range count {
					add("piece", fmt.Sprintf("%s%d", prefix, i), false)
				}
			case 2:
				add("place", "north", true)
				add("place", "south", true)
			}
			return wire.Response{V: 1, OK: true, Rev: 1, Data: wire.ExpandData{Node: n}}
		case "preview":
			return wire.Response{V: 1, OK: true, Rev: 1, Data: wire.PreviewData{}}
		case "commit":
			written = q.Action
			return wire.Failure("STALE_BASIS")
		}
		return f.delegate(ctx, q)
	}
	run := func(args ...string) string {
		var out strings.Builder
		Shell(t.Context(), call, c, args, &out)
		return out.String()
	}
	has(t, run(), "1 short piece=old0 place=north", "16 short piece=old7 place=south", "17 long: open with bge turn show 17")
	if reads != 20 {
		t.Fatal("reread tree", reads)
	}
	prefix = "new"
	has(t, run(), "7 short piece=new3 place=north")
	raw, err := os.ReadFile(filepath.Join(c.Dir, MemoryName))
	var m memory
	if err != nil || json.Unmarshal(raw, &m) != nil || len(m.Options) != 17 {
		t.Fatal("wrong stored menu", err)
	}
	has(t, run("do", "7", "then", "2"), "USAGE")
	if written != nil {
		t.Fatal("a chain wrote")
	}
	has(t, run("do", "7"), "STALE_BASIS")
	if written == nil || written.Kind != "short" || written.Path[1].IDs[0] != "new3" || written.Path[2].IDs[0] != "north" {
		t.Fatal("wrong write", written)
	}
}

func TestFirstSightMenuLimit(t *testing.T) {
	for _, n := range []int{menuLines - 1, menuLines} {
		lines := make([]shownLine, n)
		lines[0] = shownLine{branch: &node{}, expanded: make([]shownLine, 2)}
		parts := []part{{lines: lines}}
		openSmall(parts)
		if len(parts[0].lines) != menuLines || (parts[0].lines[0].branch != nil) != (n == menuLines) {
			t.Fatal("menu overflow", n)
		}
	}
}
