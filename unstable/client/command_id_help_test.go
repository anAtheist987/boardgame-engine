package client

import (
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func TestCommandIDHelp(t *testing.T) {
	for _, lang := range []string{"en", "zh"} {
		o := Output{Lang: lang}
		all, code := o.Parse([]string{"help", "developers"}, nil)
		if code != "" {
			t.Fatal(code)
		}
		for _, cmd := range []string{"new", "commit", "draft", "undo", "table"} {
			t.Run(lang+"/"+cmd, func(t *testing.T) {
				page, code := o.Parse([]string{cmd, "--help"}, nil)
				if code != "" {
					t.Fatal(code)
				}
				want := 1
				if cmd == "table" {
					want = 4
				}
				for line := range strings.SplitSeq(page.Help, "\n") {
					if !strings.HasPrefix(line, "  bge "+cmd+" ") || !strings.Contains(line, "--command-id") {
						continue
					}
					want--
					if !strings.Contains(all.Help, line+"\n") {
						t.Error("synopsis missing from developer help")
					}
					checkCommandIDExample(t, o, line)
				}
				if want != 0 {
					t.Fatal("unexpected number of write synopses")
				}
			})
		}
	}
}

func checkCommandIDExample(t *testing.T, o Output, line string) {
	t.Helper()
	line = strings.NewReplacer("ctl.undo@N", "ctl.undo@2", "--to REV", "--to 1", "touch|key|speech", "touch").Replace(line)
	// Keep the printed separator and leave channel and window IDs alone.
	prefix, rest, _ := strings.Cut(line, "--command-id")
	ids := []string{"-0123456789_abcd", "--flag_like-ID_9", "demo_revert_0001", strings.Repeat("9", 16), strings.Repeat("-", 64)}
	for _, id := range ids {
		example := prefix + "--command-id" + strings.Replace(rest, "ID", id, 1)
		args := strings.Fields(example)[1:]
		flags, _, ok := split(args[1:])
		if !ok || flags["--command-id"] != id {
			t.Errorf("advertised spelling lost %q in %s", id, line)
			return
		}
		// Stop before file flags would open a config, action, path or policy.
		if strings.Contains(line, " FILE") {
			continue
		}
		inv, code := o.Parse(args, nil)
		if code != "" || inv.Request.CommandID != id {
			t.Fatalf("parse %q: %s", id, code)
		}
		raw, err := wire.Canonical(inv.Request)
		q, decodeErr := wire.DecodeRequest(raw)
		if err != nil || decodeErr != nil || q.CommandID != id {
			t.Fatalf("wire round trip lost %q", id)
		}
	}
}

func TestCommandIDMissingValue(t *testing.T) {
	base := []string{"undo", "-m", "m1", "-s", "A", "--basis", "ctl.undo@2"}
	for _, tail := range []string{"--command-id --to 1", "--command-id= --to 1", "--to 1 --command-id"} {
		if _, code := Parse(append(base, strings.Fields(tail)...), nil); code != "USAGE" {
			t.Fatalf("%s: got %q, want USAGE", tail, code)
		}
	}
	if _, code := Parse(append(base, "--to", "1"), nil); code != "MISSING_COMMAND_ID" {
		t.Fatalf("omitted flag: got %q", code)
	}
}
