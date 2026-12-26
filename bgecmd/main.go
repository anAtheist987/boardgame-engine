// Package bgecmd provides the command line shared by engine compositions.
package bgecmd

import (
	"context"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"bge.invalid/engine/bgecmd/console"
	gatecli "bge.invalid/engine/gate/cli"
	"bge.invalid/engine/gate/remote"
	"bge.invalid/engine/host"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/seat/launcher"
	"bge.invalid/engine/seat/pilot"
	"bge.invalid/engine/seat/turn"
	"bge.invalid/engine/unstable/client"
	"bge.invalid/engine/unstable/client/messages"
	authority "bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/replay"
	"bge.invalid/engine/wire"
)

// Options supplies optional presentation hooks for a composed command.
type Options struct {
	// PairedGames optionally supplies a separate roster and seed schedule
	// for paired capture and certification, including native workers.
	PairedGames func() []plugin.Game
	// Situation summarizes a single seat's projected view for turn reports.
	// A nil hook leaves only the seat's private notes.
	Situation func(wire.View, string) []string
	// Turn customizes the text shell for matching seat views.
	Turn turn.Hooks
	// Catalog provides the installed book directory and hosted example.
	Catalog client.Catalog
	// Starters and Explainers use lower-case game names. Both are optional.
	Starters   map[string]Starter
	Explainers map[string]client.Explainer
}

// Main runs the CLI with the default options.
func Main(games ...plugin.Game) {
	Options{}.Main(games...)
}

// Main runs the CLI on process streams and exits with its wire status.
func (o Options) Main(games ...plugin.Game) {
	os.Exit(o.Run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, games...))
}

// Run runs the CLI with the default options.
func Run(ctx context.Context, args []string, in io.Reader, out io.Writer, games ...plugin.Game) int {
	return Options{}.Run(ctx, args, in, out, games...)
}

// Run takes arguments excluding the program name.
func (o Options) Run(ctx context.Context, args []string, in io.Reader, out io.Writer, games ...plugin.Game) (exit int) {
	// Never expose a panic payload or stack to the caller. Once a write
	// reaches the transport even an unexpected failure can lose its reply.
	failure := "INTERNAL"
	var output client.Output
	defer func() {
		if recover() != nil {
			exit = output.Write(out, wire.Failure(failure), "")
		}
	}()
	// Remote owns its argv, including any display flags after "--".
	if len(args) > 0 && args[0] == "remote" {
		return remote.RunCLIContext(ctx, args[1:], out, os.Stderr)
	}
	output, args, valid := client.Options(args, out)
	output.Catalog = o.Catalog
	if !valid {
		output.Human = output.Human && !output.JSON
		return output.Write(out, wire.Failure("USAGE"), "USAGE.language")
	}
	if output.JSON && len(args) > 0 && (args[0] == "help" || args[0] == "--help") {
		if len(args) == 1 {
			return wireHelp(out, "")
		}
		if len(args) == 2 && args[1] != "developers" && args[1] != "" {
			return wireHelp(out, args[1])
		}
	}
	if len(args) == 0 && !output.JSON {
		if _, err := io.WriteString(out, client.Welcome(output.Lang)); err != nil {
			return wire.ExitInternal
		}
		return wire.ExitOK
	}
	// Process entry points own their input streams. Replay never opens
	// the host, constructs a title catalog or connects to a live seat.
	if len(args) > 0 {
		switch args[0] {
		case "start", "operator", "play", "serve", "pilot", "turn":
			var stop context.CancelFunc
			ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
			defer stop()
		}
		if output.Lang == "zh" && (len(args) == 2 && args[1] == "--help" && (args[0] == "operator" || args[0] == "turn") ||
			args[0] == "serve" && slices.Contains(args, "--replay") && slices.Contains(args, "--help")) {
			if _, err := io.WriteString(out, output.ProcessHelp()); err != nil {
				return wire.ExitInternal
			}
			return wire.ExitOK
		}
		switch args[0] {
		case "gate":
			// Paired and certify own their transport flags, even without a separate roster.
			if len(args) > 1 && (args[1] == "paired" || args[1] == "certify") {
				if o.PairedGames != nil {
					games = o.PairedGames()
				}
			} else if slices.Contains(args[1:], "--remote") {
				return runRemoteGate(ctx, args[1:], out)
			}
			exe, _ := os.Executable()
			return gatecli.Run(args[1:], out, authority.InstalledRoot(exe), games...)
		case "play":
			output.Human = true
			return output.Play(ctx, args[1:], in, out)
		case "turn":
			failure = "OUTCOME_UNKNOWN"
			return o.turnReport(ctx, args[1:], output, out)
		case "operator":
			output.Human = true
			code := console.RunIn(ctx, args[1:], in, out, output.Lang, games...)
			switch code {
			case wire.ExitUsage:
				if len(args) == 1 {
					output.Hint(out, "USAGE.operator_no_args")
				} else {
					output.Hint(out, "USAGE.operator_invalid_config")
				}
			case wire.ExitNotYours:
				output.Hint(out, "NOT_YOURS.operator_in_seat_shell")
			case wire.ExitRejected:
				output.Hint(out, "UNSUPPORTED.unknown_game")
			case wire.ExitInternal:
				output.Hint(out, "INTERNAL")
			}
			return code
		case "serve":
			if slices.Contains(args[1:], "--replay") {
				code := replay.Run(ctx, args[1:], out)
				if code == wire.ExitUsage {
					io.WriteString(out, messages.Line(output.Lang, "HELP.unavailable")+"\n")
				} else if code != wire.ExitOK {
					io.WriteString(out, messages.Line(output.Lang, "HELP.port")+"\n")
				}
				return code
			}
		}
	}

	if (output.Command == "start" || output.Command == "lang" || output.Command == "help") && !output.JSON {
		output.Human = true
	}
	inv, code := output.Parse(args, in)
	output.Request = inv.Request
	if code != "" {
		return output.Write(out, wire.Failure(code), "")
	}
	if inv.Help != "" {
		if output.Command == "explain" && !output.JSON {
			inv.Help += o.explainExample(output.Lang)
		}
		if _, err := io.WriteString(out, inv.Help); err != nil {
			return wire.ExitInternal
		}
		return wire.ExitOK
	}
	if inv.Language != nil {
		return output.Language(out, *inv.Language)
	}
	if inv.Start != "" {
		if output.JSON {
			return output.Write(out, wire.Failure("USAGE"), "")
		}
		if !client.Unbound() {
			return output.Write(out, wire.Failure("NOT_YOURS"), "NOT_YOURS.operator_in_seat_shell")
		}
		if inv.Start == "demo" {
			return o.startDemo(ctx, output, in, out)
		}
		if start := o.Starters[inv.Start]; start != nil {
			return start(ctx, output, in, out)
		}
		return output.Write(out, wire.Failure("UNSUPPORTED"), "")
	}
	if inv.Contents || inv.Explain != nil {
		if !client.Unbound() {
			return output.Write(out, wire.Failure("UNSUPPORTED"), "UNSUPPORTED.bound")
		}
		if inv.Explain != nil {
			return output.Explain(out, *inv.Explain, o.Explainers[strings.ToLower(inv.Request.Game)])
		}
		return output.Book(out, installedRoot(), true)
	}
	if inv.Request.Cmd == "rule" && client.Unbound() {
		return output.Book(out, installedRoot(), false)
	}
	if inv.Pilot != nil {
		output.Request.Match, output.Request.Seat = inv.Pilot.Match, inv.Pilot.Seat
		bound, err := launcher.PilotHandler()
		if err != nil {
			return output.NoBinding(out)
		}
		// Only the driver can resolve an uncertain write on this binding.
		failure = "OUTCOME_UNKNOWN"
		result := pilot.Run(ctx, bound, *inv.Pilot)
		return output.Pilot(out, result)
	}
	if inv.Store != "" {
		cfg := host.Config{Dir: inv.Store, Endpoint: inv.Endpoint, Games: plugin.Compose(games...)}
		if err := host.Serve(ctx, cfg); err != nil {
			return output.Write(out, wire.Failure("INTERNAL"), "")
		}
		return wire.ExitOK
	}
	if inv.Batch {
		return client.Batch(ctx, inv.Request, out)
	}
	if inv.Request.IsWrite() {
		failure = "OUTCOME_UNKNOWN"
	}
	return output.Send(ctx, out)
}

// Only a registered explainer can supply example arguments. Pick one in
// stable order without loading any title reference or installed book.
func (o Options) explainExample(lang string) string {
	if len(o.Explainers) == 0 || !client.Unbound() {
		return ""
	}
	for _, game := range slices.Sorted(maps.Keys(o.Explainers)) {
		if !wire.ValidID(game) {
			continue
		}
		example, ok := o.Explainers[game].(interface{ ExplainExample() string })
		if !ok {
			continue
		}
		args := example.ExplainExample()
		selector, trigger, hasTrigger := strings.Cut(args, " ")
		if kind, face, qualified := strings.Cut(selector, "/"); qualified {
			if !wire.ValidID(kind) || !wire.ValidID(face) {
				continue
			}
		} else if !wire.ValidID(selector) {
			continue
		}
		if hasTrigger && !wire.ValidID(trigger) {
			continue
		}
		return "  bge explain " + game + " " + args + " --lang " + lang + " --human\n"
	}
	return ""
}

func installedRoot() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return authority.InstalledRoot(exe)
}
