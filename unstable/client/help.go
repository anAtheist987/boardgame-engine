package client

import (
	"strings"

	"bge.invalid/engine/unstable/client/messages"
)

var commands = []struct{ name, usage string }{
	{"lang", "[zh | en]"},
	{"start", "demo"},
	{"new", "-m MATCH -s SEAT --command-id=ID --game GAME --config FILE"},
	{"view", "-m MATCH -s SEAT [--expand-first]"},
	{"expand", "-m MATCH -s SEAT --basis ID@N [--path FILE] [--cursor C]"},
	{"preview", "-m MATCH -s SEAT --basis ID@N --action FILE"},
	{"commit", "-m MATCH -s SEAT --basis ID@N --command-id=ID --action FILE [--preview-first]"},
	{"draft", "-m MATCH -s SEAT --basis ID@N --command-id=ID (add|remove|seal) --path FILE"},
	{"undo", "-m MATCH -s SEAT --basis ctl.undo@N --command-id=ID --to REV"},
	{"log", "-m MATCH -s SEAT [--after EVENT] [--limit 1..200]"},
	{"wait", "-m MATCH -s SEAT --timeout 1..60000 [--after REV]"},
	{"rule", "[GAME [REF | WORDS]]"},
	{"explain", "GAME ITEM [TRIGGER]"},
	{"rule", "GAME --grep PATTERN [--regex]"},
	{"why", "-m MATCH -s SEAT (--event EVENT | --ref REF)"},
	{"doctor", "[--game GAME]"},
	{"table", "-m MATCH -s SEAT status"},
	{"table", "-m MATCH -s SEAT activity --command-id=ID --input touch|key|speech"},
	{"table", "-m MATCH -s SEAT configure --command-id=ID --policy FILE"},
	{"table", "-m MATCH -s SEAT revoke --command-id=ID"},
	{"table", "-m MATCH -s SEAT send --command-id=ID --channel ID --window ID --text TEXT"},
	{"table", "-m MATCH -s SEAT inbox --channel ID --after MESSAGE"},
	{"serve", "--store DIR --endpoint ADDR"},
	{"serve", "--replay FILE [--listen 127.0.0.1:0]"},
	{"turn", "-m MATCH -s SEAT [do N | show N | more | find WORD... | board [WORD] | report | note TEXT] [--wait SECONDS] [--full]"},
	{"pilot", "-m MATCH -s SEAT [--count N] [--wait-ms MS] [--human]"},
}

func Welcome(lang string) string {
	t := messages.Lookup(lang, "USAGE.no_args", nil)
	return t.What + "\n\n  " + strings.Join(t.Next, "\n  ") + "\n\n" + messages.Line(lang, "LANG.switch") + "\n"
}

func PlayerHelp(lang string) string {
	return Welcome(lang) + "\n" + screenLines(lang, "HELP.trial", "HELP.choose", "HELP.learn", "HELP.more", "HELP.search", "HELP.developers")
}

func screenLines(lang string, keys ...string) string {
	var b strings.Builder
	for _, key := range keys {
		b.WriteString(messages.Line(lang, key))
		b.WriteByte('\n')
	}
	return b.String()
}

func playKeys(lang string) string {
	return screenLines(lang, "HELP.play", "HELP.learn", "HELP.event", "HELP.pages", "HELP.inspect", "HELP.wait_seconds", "HELP.changes", "HELP.details")
}

const quickStart = `
Play DEMO in two shells

1. In a private directory outside Git, run this command in an unbound shell.
   bge operator --store demo-store -m m1 --game DEMO --human A

2. Keep the first shell open. Copy the entire printed play command into
   a second unbound shell on this machine. On Windows, use PowerShell.
   The command opens the seat directory and runs bge play.

3. Enter 1 to preview Finish. Enter r to read the rule, then y to confirm
   or n to go back. Type stop in the first shell when you finish.

Usage for interactive play
  bge play -m MATCH -s SEAT
  bge operator --store DIR -m MATCH --game GAME [--config FILE]
               [--human SEAT]... [--agent SEAT]... [--launcher EXE] [--ttl 8h]

Only single-seat DEMO can omit --config. Assign each seat once. Repeat
--human or --agent for more seats. Agents require an absolute --launcher
path. The default lifetime is 8h. Reuse the store and match to resume.
See bge operator --help and bge play --help for details.

`

const playHelp = `Usage
  bge play -m MATCH -s SEAT

Keep bge operator running. Paste its printed command into a second unbound
shell (PowerShell on Windows). It runs play in your seat directory.
If you're already there, use your own match and seat in this example.
  bge play -m m1 -s A
The binding comes from .bge-seat or BGE_ENDPOINT. If both are present
they must agree. Play keeps the same binding until exit.

Use one line per choice. A single prompt opens automatically. Pick from
the options below it, or press b to see prompts and controls.
  1, 2, ...    choose a numbered prompt, control or option
  d [NUMBER]   inspect full option IDs and paths on this page before preview
  d            at confirmation, read the same preview again
  i [KIND]     review your pieces or a visible kind, plus tracks, without refresh
  p            next page
  b / cancel   go back one step / return to prompts
  u / a        open undo / amend when offered
  r [REF]      read the cited rule, or supply a full reference if none is shown
  l [EVENT]    read the next log page, or start after EVENT (0 for start)
  why          read the rule behind the current choice or refusal
  why EVENT    explain a visible event (for example, why 2 after event #2)
  w [SECONDS]  wait once, 0.001 to 60 seconds (default 1.5), then refresh
  v            refresh the view and discard any selection
  ? / + / q    show help / more keys / quit

For an integer, start at the minimum and follow the displayed step.
For a subset, enter distinct option numbers such as 3 1 or 1,3. Enter
none only when the minimum is 0. The server's order is preserved.

Preview shows what would happen. Nothing is submitted until you enter
y to confirm. Enter n to go back. On DEMO, 1 previews Finish.
Quitting or EOF before confirmation leaves that choice unsubmitted.

After OUTCOME_UNKNOWN, your move may already be committed. Enter retry
to resend the exact same request. Quitting with q or reaching EOF loses
the in-memory retry. Reconnect and check view and log before acting again.
`

func known(cmd string) bool {
	for _, c := range commands {
		if c.name == cmd {
			return true
		}
	}
	return false
}

func help(cmd string) string { return Output{Lang: "en"}.helpIn(cmd) }

func (o Output) helpIn(cmd string) string {
	if cmd == "rule" {
		return screenLines(o.Lang, "HELP.usage", "RULE.search_help", "RULE.examples") + "  bge rule --human\n  bge rule demo --human\n  bge rule demo 1 --human\n  bge rule demo --grep Finish --human\n" + screenLines(o.Lang, "HELP.developers")
	}
	if o.Lang == "zh" {
		return o.chineseHelp(cmd)
	}
	lang := o.Lang
	var b strings.Builder
	if cmd == "" {
		b.WriteString(Welcome(lang))
		b.WriteString(quickStart)
		if o.Catalog != nil {
			if example := o.Catalog.HostedCommand(); example != "" {
				b.WriteString(o.Catalog.Line(lang, "HELP.hosted") + "\n  " + example + "\n\n")
			}
		}
		b.WriteString("Other commands\n")
	} else {
		b.WriteString("Usage\n")
	}
	for _, c := range commands {
		if cmd == "" || c.name == cmd {
			b.WriteString("  bge " + c.name + " " + c.usage + "\n")
		}
	}
	if cmd == "lang" {
		b.WriteString(screenLines(lang, "LANG.current", "LANG.choices", "LANG.override"))
		return b.String()
	}
	if cmd == "start" {
		b.WriteString("Play here or resume the saved table. Enter q to leave. Only confirmed moves are saved.\n")
		return b.String()
	}
	if cmd == "" || cmd == "rule" || cmd == "explain" {
		b.WriteString(o.line("RULE.search_help") + "\n")
		b.WriteString(`
Outside a seat, read the installed book with bge rule demo, then type
bge rule demo 1 or bge rule demo --grep Finish. A seat always reads
its pinned edition. Public item descriptions depend on the installed game.
`)
		if cmd == "explain" {
			return b.String()
		}
	}
	if cmd == "serve" {
		b.WriteString(`
For a live host, use a private store outside Git and a local Windows pipe
(\\.\pipe\bge-NAME) or an absolute Unix socket path. Stop with Ctrl+C.
Starting the host grants no seat access.

Use bge serve --replay FILE for a read-only recording on loopback.
For example, bge serve --replay FILE --listen 127.0.0.1:0 prints its URL.
`)
		return b.String()
	}
	if cmd == "" || cmd == "pilot" {
		b.WriteString(`
Pilot requires a delegate relay in BGE_ENDPOINT or .bge-seat in this
directory. Both must agree if present. Only a single authorized forced
choice can be played automatically. Other decisions return to the harness.
--count limits confirmed writes (positive, default 1). --wait-ms sets
the idle wait (0-60000 ms, default 0). Stop with Ctrl+C.
Use --human to read the reason and confirmed count. An uncertified
view stops automation. On OUTCOME_UNKNOWN, a move may already be committed.
Check view and log before another run. Pending requests are never saved.
`)
	}
	if cmd == "pilot" {
		return b.String()
	}
	if cmd == "" || cmd == "view" || cmd == "commit" {
		b.WriteString(`
Optional JSON shortcuts (also with --json-stdin, never --human)
view --expand-first returns {view,expand} for one seat. Only a single
prompt opens its first page. No option is selected.
commit --preview-first returns {view,preview,commit}. Supply an explicitly
chosen action, basis and ID. Stops, irreversible effects, reserved choices,
uncertified seats and changed decisions cannot submit. A successful preview
with commit:null exits 2. Null means unsent. Check each ordinary reply.
After an uncertain write, reconcile only the identical ordinary commit
on the original binding. Never repeat a shortcut to recover a receipt.
`)
	}
	if cmd != "" {
		b.WriteString("  bge " + cmd + " --json-stdin\n")
	}
	b.WriteString(`
Scripted requests
List wire commands with bge help --json. Read one example with bge help view --json.
Use bge <cmd> --help locally. Clients use the seat relay in BGE_ENDPOINT
or .bge-seat in this directory. If both are present they must agree.
For v1 request commands, use bge <cmd> --json-stdin
for one UTF-8 request up to 1 MiB with v=1,
matching cmd and no business flags.
  Input for bge view --json-stdin  {"v":1,"cmd":"view","match":"m1","seat":"A"}
Use --details for technical reports, including citations and revisions.
Terminals show text. Use --human for text in a pipe or --json for a JSON
reply with next steps in empty fix lists. Plain pipes and --json-stdin keep
the original wire format. Select en or zh with --lang or BGE_LANG. For flag
values beginning with a dash use --name=value.

Start with view. Use a prompt's id@ver as the basis. With no prompt,
stop at where=["terminal"] or wait with a timeout in milliseconds.
Expand from [] and follow option paths. Reuse the prefix for each cursor.
Preview a complete action before writing. FILE contains UTF-8 JSON.
  Config  {"scenario":"single","seats":["A"],"variants":{}}
  Action  {"kind":"finish","path":[{"name":"kind","ids":["finish"]}]}
A draft path starts with the draft.add, draft.remove or draft.seal kind
step. Add and remove take itemId next. Seal takes only the kind step.
Undo targets a seat revision. Log starts after event 0 and defaults to 50.

Supply a fresh command ID per write (16-64 ASCII letters, digits, _ or -).
Keep the request. After OUTCOME_UNKNOWN, the write may already be committed.
Retry only the exact same request, including its command ID.
Refresh view after a replay. Hints are never executed automatically.
Exits  0 success or wait timeout  1 system failure  2 rejected
       3 stale basis (refresh view)  4 access denied  5 invalid request
`)
	return b.String()
}
