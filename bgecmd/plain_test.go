package bgecmd

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"bge.invalid/engine/unstable/client/messages"
)

// Exercise the public dispatcher, including automatic opening, a rejection,
// a retry at confirmation, log inspection, undo and recovery. A transcript
// containing no replies must fail just as one with diagnostic fields does.
func TestPlainScreen(t *testing.T) {
	forbidden := regexp.MustCompile(`(?i)\b(prompt|ordered|forced|enum|exact|revision|hash|effective|path|receipt|usage|unknown_ref|internal|not_yours|stale_basis|rules_pinned)\b|p[0-9]+@[0-9]+|choose\s+kind|kind=\[|ctl\.undo|\(engine\)|\(rule,\s*decimal\)|[a-z]+:(rules|wire)#`)
	for _, lang := range []string{"en", "zh"} {
		t.Run(lang, func(t *testing.T) {
			freshShell(t)
			t.Setenv("BGE_LANG", lang)
			screen := func(want int, cmd, input string) string {
				t.Helper()
				var buf bytes.Buffer
				exit := run(t.Context(), strings.Fields(cmd), strings.NewReader(input), &buf)
				text := buf.String()
				if exit != want || strings.TrimSpace(text) == "" {
					t.Fatalf("%s exit %d\n%s", cmd, exit, text)
				}
				if found := forbidden.FindString(text); found != "" {
					t.Fatalf("%s leaked %q\n%s", cmd, found, text)
				}
				return text
			}
			welcome := screen(0, "", "")
			help := screen(0, "--help", "")
			if !strings.HasPrefix(help, welcome) || strings.Count(help, "\n") > 15 || !strings.Contains(help, "bge help developers") || strings.Contains(help, "--json-stdin") {
				t.Fatal(help)
			}
			screen(5, "helo --human", "")
			screen(2, "rule demo missing --human", "")
			move, title := "Finish", "Finish the demo"
			full := "This demo has one seat. When the game starts, your only move is Finish, which ends the game right away."
			reason := "When the game starts, your only move is Finish, which ends the game right away."
			if lang == "zh" {
				move, title = "结束试玩", "结束试玩"
				full = "这是单人试玩局。开局后只有一步可选：结束试玩。确认后本局随即结束。"
				reason = "开局后只有一步可选：结束试玩。确认后本局随即结束。"
			}
			if !strings.Contains(screen(0, "rule demo --human", ""), "1 | "+title) {
				t.Fatal("wrong contents caption")
			}
			search := strings.TrimSpace(screen(0, "rule demo --grep Finish --human", ""))
			lines := strings.Split(search, "\n")
			open := strings.TrimSpace(lines[len(lines)-1])
			if open != "bge rule demo 1 --human" || !strings.Contains(search, title) {
				t.Fatal(search)
			}
			rule := screen(0, strings.TrimPrefix(open, "bge "), "")
			if !strings.Contains(rule, title+"\n\n") || !strings.Contains(strings.Join(strings.Fields(rule), " "), full) {
				t.Fatal(rule)
			}
			game := screen(0, "start demo", "y\n999\n?\n1\nhelo\nwhy 2\nwhy\nr\ny\nwhy 2\nl 0\nq\n")
			line := func(key string) string { return messages.Line(lang, key) }
			intro := strings.ReplaceAll(line("DEMO.intro"), "Finish", move)
			if strings.Count(game, " Enter.")+strings.Count(game, "(Enter)") != 1 || !strings.Contains(strings.Join(strings.Fields(game), " "), full) || (lang == "zh" && strings.Contains(game, "Finish")) {
				t.Fatal(game)
			}
			for _, part := range []string{intro, "1. " + move, line("TURN.number"), line("TURN.misheard"), messages.Lookup(lang, "UNKNOWN_REF.why_event_missing", nil).What, reason, line("RULE.more"), messages.Line(lang, "TURN.why", "{number}", "2"), "1. " + line("TURN.again"), "2. " + line("TURN.undo"), line("TURN.ended"), line("DEMO.leave")} {
				if !strings.Contains(game, part) {
					t.Errorf("missing %q\n%s", part, game)
				}
			}
			// Check the transition itself, before any subsequent question or
			// reopen can supply the missing game-over message.
			end := messages.Lookup(lang, "TERMINAL.play_game_over", nil).What
			_, after, found := strings.Cut(game, end)
			panel, _, menu := strings.Cut(after, line("TURN.finished_menu"))
			if !found || !menu || !strings.Contains(panel, "2. "+line("TURN.undo")) || !strings.Contains(panel, messages.Line(lang, "TURN.why", "{number}", "2")) {
				t.Fatalf("missing game-over actions after the move: %s", game)
			}
			again := screen(0, "start demo", "why\n2\ny\nq\n")
			if !strings.Contains(again, messages.Lookup(lang, "TERMINAL.play_game_over", nil).What) || !strings.Contains(again, reason) || strings.Contains(again, intro) || strings.Contains(again, "Enter") || !strings.HasPrefix(again, line("DEMO.resume")+"\n") {
				t.Fatal(again)
			}
			if !strings.Contains(again, line("TURN.undone")) || !strings.Contains(again, "1. "+move) {
				t.Fatal(again)
			}
		})
	}
}

func TestScreenDetails(t *testing.T) {
	freshShell(t)
	t.Setenv("BGE_LANG", "zh")
	var b bytes.Buffer
	if code := run(t.Context(), []string{"start", "demo"}, strings.NewReader("1\nr\nd\ny\nd\nq\n"), &b); code != 0 {
		t.Fatal(code)
	}
	for _, field := range []string{"Prompt p1@1", "kind=[finish]", "(engine)", "revision 0", "(rule, decimal)", "Hash", "Path", "Effective", "Receipt", "ctl.undo@2", "DEMO:rules#1", "1. Finish", "your only action is finish", "结束试玩"} {
		if !strings.Contains(b.String(), field) {
			t.Errorf("d omitted %s\n%s", field, b.String())
		}
	}
}

func TestTrialDisplayOnly(t *testing.T) {
	freshShell(t)
	for _, cmd := range []string{"rule demo 1", "rule demo 1 --json", "rule demo 1 --details", "rule demo --grep Finish", "rule demo"} {
		var english, chinese bytes.Buffer
		for lang, out := range map[string]*bytes.Buffer{"en": &english, "zh": &chinese} {
			if run(t.Context(), strings.Fields(cmd+" --lang "+lang), nil, out) != 0 {
				t.Fatal(cmd)
			}
		}
		if !bytes.Equal(english.Bytes(), chinese.Bytes()) || !strings.Contains(chinese.String(), "Finish the demo") || strings.Contains(chinese.String(), "结束试玩") {
			t.Fatalf("%s changed raw data", cmd)
		}
		if strings.HasPrefix(cmd, "rule demo 1") && !strings.Contains(chinese.String(), "your only action is finish") {
			t.Fatal(cmd)
		}
	}
}

func TestTrialHistoryAndReplay(t *testing.T) {
	for _, lang := range []string{"en", "zh"} {
		t.Run(lang, func(t *testing.T) {
			freshShell(t)
			t.Setenv("BGE_LANG", lang)
			play := func(keys string) string {
				t.Helper()
				var out bytes.Buffer
				if exit := run(t.Context(), []string{"start", "demo"}, strings.NewReader(keys), &out); exit != 0 {
					t.Fatalf("exit %d: %s", exit, &out)
				}
				return out.String()
			}
			line := func(k string) string { return messages.Line(lang, k) }
			menu := "1. " + line("TURN.again") + "\n  2. " + line("TURN.undo")
			first := play("2\nwh\n1\ny\nq\n")
			for _, part := range []string{line("TURN.only_one"), line("TURN.suggest_why"), menu} {
				if !strings.Contains(first, part) {
					t.Fatalf("missing %s in %s", part, first)
				}
			}
			event := "2. " + line("TURN.ended")
			for range 2 {
				reopened := play("l 0\nq\n")
				if !strings.Contains(reopened, menu) || !strings.Contains(reopened, event) {
					t.Fatal(reopened)
				}
			}
			history := play("2\ny\nwhy\nwhy 2\nwhy 3\nq\n")
			undo := messages.Line(lang, "EVENT.self_undo", "{number}", "3")
			finish := messages.Line(lang, "EVENT.self_finish", "{number}", "2")
			if strings.Count(history, undo) != 2 || !strings.Contains(history, finish) || strings.Contains(history, line("RULE.control")) {
				t.Fatal(history)
			}
			next := play("1\ny\n1\nl 0\nq\n")
			if !strings.Contains(next, line("DEMO.fresh")) || strings.Contains(next, event) || !strings.Contains(next, "1. "+line("TURN.created")) {
				t.Fatal(next)
			}
			fresh := play("l 0\n1\ny\nq\n")
			if strings.Contains(fresh, event) || !strings.Contains(fresh, menu) || !strings.Contains(fresh, messages.Line(lang, "TURN.why", "{number}", "2")) {
				t.Fatal(fresh)
			}
		})
	}
}
