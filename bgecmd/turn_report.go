package bgecmd

import (
	"context"
	"io"
	"strings"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/client"
)

// The turn driver emits a text summary with its final status on the last
// line. A seat can disappear between connecting and reading the reply.
// An INTERNAL read failure alone cannot distinguish revocation from a
// stopped table. Avoid recommending an automatic retry in either case.
// Leave uncertain writes and every other driver report intact.
func (opts Options) turnReport(ctx context.Context, args []string, o client.Output, out io.Writer) int {
	var b strings.Builder
	exit := opts.runTurn(ctx, args, o.Lang, &b)
	if o.Lang == "zh" {
		if exit == wire.ExitUsage {
			io.WriteString(out, o.ProcessHelp())
			return exit
		}
		if exit == wire.ExitNotYours {
			o.Hint(out, "NOT_YOURS.no_table_turn")
			return exit
		}
	}
	text := b.String()
	if exit == wire.ExitRejected {
		last := strings.LastIndexByte(strings.TrimSuffix(text, "\n"), '\n') + 1
		if strings.HasPrefix(text[last:], "INTERNAL ") {
			if _, err := io.WriteString(out, text[:last]+"INTERNAL "); err != nil {
				return wire.ExitInternal
			}
			o.Hint(out, "INTERNAL.turn")
			return exit
		}
	}
	if _, err := io.WriteString(out, text); err != nil {
		return wire.ExitInternal
	}
	return exit
}
