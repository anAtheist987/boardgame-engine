package client

import (
	"strings"

	"bge.invalid/engine/unstable/client/messages"
)

// Keep literal commands, flags, IDs and examples copyable in either language.
func (o Output) chineseHelp(cmd string) string {
	var b strings.Builder
	lines := func(keys ...string) { b.WriteString(screenLines(o.Lang, keys...)) }
	if cmd == "" {
		b.WriteString(Welcome(o.Lang) + "\n")
		lines("HELP.seats")
		b.WriteString("  bge operator --store demo-store -m m1 --game DEMO --human A\n")
		lines("HELP.setup", "HELP.operator", "HELP.delegation")
		if o.Catalog != nil {
			if example := o.Catalog.HostedCommand(); example != "" {
				b.WriteString(o.Catalog.Line(o.Lang, "HELP.hosted") + "\n")
				b.WriteString("  " + example + "\n")
			}
		}
		lines("HELP.commands")
	} else {
		lines("HELP.usage")
	}
	if cmd == "" || cmd == "play" {
		b.WriteString("  bge play -m MATCH -s SEAT\n")
	}
	if cmd == "" || cmd == "operator" {
		b.WriteString("  bge operator --store DIR -m MATCH --game GAME [--config FILE]\n    [--human SEAT]... [--agent SEAT]... [--launcher EXE] [--ttl 8h]\n")
	}
	for _, c := range commands {
		if cmd == "" || c.name == cmd {
			b.WriteString("  bge " + c.name + " " + c.usage + "\n")
		}
	}
	switch cmd {
	case "start":
		lines("HELP.start", "HELP.choose", "HELP.learn", "HELP.more")
	case "lang":
		lines("LANG.current", "LANG.choices", "LANG.override")
	case "play":
		lines("HELP.join")
		b.WriteString(playKeys(o.Lang))
	case "operator":
		lines("HELP.setup", "HELP.operator", "HELP.delegation")
	case "serve":
		lines("HELP.host", "HELP.replay")
	case "pilot":
		lines("HELP.pilot")
	case "turn":
		lines("HELP.turn", "HELP.turn_actions")
	case "rule", "explain":
		lines("RULE.search_help", "HELP.rules", "HELP.explain")
		b.WriteString("  bge rule demo --human\n  bge rule demo 1 --human\n  bge rule demo --grep Finish --human\n")
	default:
		if cmd == "" {
			lines("HELP.host", "HELP.replay", "HELP.pilot", "HELP.turn", "HELP.turn_actions", "HELP.rules")
		}
		if cmd == "" || cmd == "view" || cmd == "commit" {
			lines("HELP.shortcuts")
		}
		if cmd != "" {
			b.WriteString("  bge " + cmd + " --json-stdin\n")
		}
		lines("HELP.scripts", "HELP.formats", "HELP.writes", "HELP.exits")
		if cmd == "" || cmd == "view" {
			b.WriteString(messages.Line(o.Lang, "HELP.request") + "  bge view --json-stdin  {\"v\":1,\"cmd\":\"view\",\"match\":\"m1\",\"seat\":\"A\"}\n")
		}
	}
	return b.String()
}

// ProcessHelp covers entry points whose command grammars live outside Parse.
func (o Output) ProcessHelp() string { return o.helpIn(o.Command) }
