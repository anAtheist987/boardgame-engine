package bgecmd

import (
	"context"
	"flag"
	"io"
	"os"
	"slices"
	"time"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/seat/launcher"
	"bge.invalid/engine/seat/turn"
	"bge.invalid/engine/unstable/client"
)

// runTurn parses the seat's one-call loop. Its reply is compact text for a
// model to read, never a wire packet.
func (o Options) runTurn(ctx context.Context, args []string, lang string, out io.Writer) int {
	usage := func() int {
		io.WriteString(out, client.TurnHelp)
		return wire.ExitUsage
	}
	if len(args) == 1 && args[0] == "--help" {
		io.WriteString(out, client.TurnHelp)
		return wire.ExitOK
	}
	c := turn.ShellConfig{Dir: ".", Situation: o.Situation, Hooks: o.Turn}
	var wait int
	f := flag.NewFlagSet("turn", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&c.Match, "m", os.Getenv("BGE_MATCH"), "")
	f.StringVar(&c.Seat, "s", os.Getenv("BGE_SEAT"), "")
	if len(o.Turn.Languages) > 0 {
		if !slices.Contains(o.Turn.Languages, lang) {
			lang = o.Turn.Languages[0]
		}
		f.StringVar(&c.Lang, "lang", lang, "")
	}
	f.IntVar(&wait, "wait", 600, "")
	f.BoolVar(&c.Full, "full", false, "")
	// Flags may come before or after the command words.
	var words []string
	for len(args) > 0 {
		if err := f.Parse(args); err != nil {
			return usage()
		}
		args = f.Args()
		if len(args) > 0 {
			words, args = append(words, args[0]), args[1:]
		}
	}
	if len(o.Turn.Languages) > 0 && !slices.Contains(o.Turn.Languages, c.Lang) {
		return usage()
	}
	if len(words) > 0 && !slices.Contains([]string{"do", "show", "more", "find", "board", "report", "note", "rules"}, words[0]) {
		if o.Turn.Command == nil {
			return usage()
		}
		lines := c.Lookup(words)
		if lines == nil {
			return usage()
		}
		for _, line := range lines {
			io.WriteString(out, line+"\n")
		}
		return wire.ExitOK
	}
	if !wire.ValidID(c.Match) || !wire.ValidID(c.Seat) || wait < 0 || wait > 3600 {
		return usage()
	}
	c.Wait = time.Duration(wait) * time.Second
	h, err := launcher.PilotHandler()
	if err != nil {
		io.WriteString(out, "NOT_YOURS This seat is not yours to play now. Stop and ask the operator.\n")
		return wire.ExitNotYours
	}
	return turn.Shell(ctx, h, c, words, out)
}
