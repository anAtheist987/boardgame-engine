// Package console runs the local, trusted match operator outside seat shells.
package console

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"bge.invalid/engine/game"
	"bge.invalid/engine/host"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/unstable/client/messages"
	"bge.invalid/engine/wire"
)

const delegationHelp = `An agent may act autonomously (L0) on a default seat. Existing delegation
limits and orders still apply. Stop restores any policy the operator changed.
`

const usage = `bge operator --store DIR -m MATCH --game GAME [--config FILE]
             [--human SEAT]... [--agent SEAT]... [--launcher EXE] [--ttl 8h]

Use a private --store directory outside Git. Run outside any seat shell.
Only single-seat DEMO can omit --config. Try this from a private directory outside Git.
bge operator --store demo-store -m m1 --game DEMO --human A

Assign each configured seat exactly once. Agents require an absolute foreground
executable via --launcher. An active human lease blocks delegation.
` + delegationHelp + `
Keep this terminal open. Copy each human's line into a separate PowerShell
window on Windows or a POSIX shell on Unix. Type status here to check seats.
Type stop or close stdin to disconnect everyone. Saved progress survives stop.
Repeat the command with the same store to resume and get fresh play lines.
`

// Run takes the arguments following "operator". Only the process owner may
// enter this mode. A broken or conflicting binding must also fail closed.
func Run(ctx context.Context, args []string, in io.Reader, out io.Writer, games ...plugin.Game) int {
	return RunIn(ctx, args, in, out, "en", games...)
}

// RunIn selects the operator's display language. Seat commands and
// assignments never depend on the display language.
func RunIn(ctx context.Context, args []string, in io.Reader, out io.Writer, lang string, games ...plugin.Game) int {
	if len(args) == 1 && args[0] == "--help" {
		if _, err := io.WriteString(out, usage); err != nil {
			return wire.ExitInternal
		}
		return wire.ExitOK
	}
	if !unbound() {
		return failure(out, lang, "NOT_YOURS")
	}
	exe, _ := os.Executable()
	p := plan{lang: lang}
	if code := p.parse(args, exe, games...); code != "" {
		return failure(out, lang, code)
	}
	if code := p.run(ctx, in, out); code != "" {
		return failure(out, lang, code)
	}
	return wire.ExitOK
}

func unbound() bool {
	for _, key := range []string{"BGE_ENDPOINT", "BGE_MATCH", "BGE_SEAT"} {
		if _, set := os.LookupEnv(key); set {
			return false
		}
	}
	_, err := os.Lstat(".bge-seat")
	return os.IsNotExist(err)
}

func failure(out io.Writer, lang, code string) int {
	// The dispatcher supplies the translated situation and recovery steps.
	if lang == "zh" {
		return wire.Failure(code).ExitCode()
	}
	r := wire.Failure(code)
	if _, err := fmt.Fprintf(out, "%s %s\n", r.Reject.Code, r.Reject.Message); err != nil {
		return wire.ExitInternal
	}
	return r.ExitCode()
}

func (p *plan) run(ctx context.Context, in io.Reader, out io.Writer) (code string) {
	if ctx.Err() != nil {
		return ""
	}
	if p.factory.Privacy != "certified" {
		if _, err := fmt.Fprintln(out, messages.Line(p.lang, "PLAY.privacy")); err != nil {
			return "INTERNAL"
		}
	}
	// Keep the exact factory restricted by plan.validate. Do not rerun a
	// title's loader or register the other titles in this operator session.
	catalog := plugin.Compose(plugin.Game{ID: p.create.Game, Books: p.books,
		Load: func(string) (game.Factory, error) { return p.factory, nil }})
	server, err := host.Open(ctx, host.Config{Dir: p.store, Games: catalog})
	if err != nil {
		if ctx.Err() != nil {
			return ""
		}
		return "STORE_FAULT"
	}
	s := session{plan: p, host: server}
	lifetime, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		if closeCode := s.close(); closeCode != "" && code != "OUTCOME_UNKNOWN" {
			code = closeCode
		}
	}()
	if code := s.start(lifetime); code != "" {
		return code
	}
	if lifetime.Err() != nil {
		return ""
	}
	return s.interact(lifetime, in, out)
}

func (s *session) instructions() string {
	var text strings.Builder
	key := "HOST.created"
	if s.resumed {
		key = "HOST.resumed"
	}
	fmt.Fprintln(&text, messages.Line(s.lang, key, "{game}", s.create.Game, "{match}", s.create.Match, "{ttl}", s.ttl.String()))
	fmt.Fprintln(&text, messages.Line(s.lang, "HOST.store"))
	shell := "POSIX shell"
	if runtime.GOOS == "windows" {
		shell = "PowerShell window"
	}
	if s.lang == "zh" {
		shell = strings.Fields(shell)[0]
	}
	for _, b := range s.bindings {
		if b.role == host.Principal {
			fmt.Fprintln(&text, messages.Line(s.lang, "HOST.human", "{seat}", b.seat, "{shell}", shell))
			fmt.Fprintln(&text, b.play(s.create.Match, s.harness.BGE))
		} else {
			fmt.Fprintln(&text, messages.Line(s.lang, "HOST.agent", "{seat}", b.seat))
		}
	}
	if s.harness.Executable != "" {
		if s.lang == "zh" {
			fmt.Fprintln(&text, messages.Line(s.lang, "HELP.delegation"))
		} else {
			text.WriteString(delegationHelp)
		}
	}
	fmt.Fprintln(&text, messages.Line(s.lang, "HOST.saved"))
	fmt.Fprintln(&text, messages.Line(s.lang, "HOST.ready"))
	return text.String()
}

func (s *session) role(role host.Role) string {
	if role == host.Principal {
		return messages.Line(s.lang, "HOST.person")
	}
	return messages.Line(s.lang, "HOST.delegate")
}

func (s *session) status() string {
	var text strings.Builder
	fmt.Fprintln(&text, messages.Line(s.lang, "HOST.status", "{match}", s.create.Match))
	for _, b := range s.bindings {
		state := "HOST.active"
		select {
		case <-b.live.Done():
			state = "HOST.retired"
		default:
		}
		fmt.Fprintln(&text, b.seat, s.role(b.role), messages.Line(s.lang, state))
	}
	return text.String()
}

func (s *session) interact(ctx context.Context, in io.Reader, out io.Writer) string {
	if _, err := io.WriteString(out, s.instructions()); err != nil {
		return "INTERNAL"
	}
	retired := make(chan int, len(s.bindings))
	for i, b := range s.bindings {
		go func() {
			<-b.live.Done()
			retired <- i
		}()
	}
	commands := make(chan string)
	go readCommands(ctx, in, commands)
	remaining := len(s.bindings)
	for remaining > 0 {
		select {
		case <-ctx.Done():
			return ""
		case i := <-retired:
			b := &s.bindings[i]
			if b.live.Close() != nil || b.remove() != nil {
				return "INTERNAL"
			}
			if _, err := fmt.Fprintln(out, messages.Line(s.lang, "HOST.closed", "{seat}", b.seat, "{role}", s.role(b.role))); err != nil {
				return "INTERNAL"
			}
			remaining--
		case command, ok := <-commands:
			if !ok || command == "stop" {
				return ""
			}
			answer := messages.Line(s.lang, "HOST.command") + "\n"
			switch command {
			case "status":
				answer = s.status()
			case "error":
				return "INTERNAL"
			}
			if _, err := io.WriteString(out, answer); err != nil {
				return "INTERNAL"
			}
		}
	}
	return ""
}

// Keep input independent of cancellation and expiry. A blocked reader is
// caller-owned and holds no grant, relay, output stream or store reference.
func readCommands(ctx context.Context, in io.Reader, commands chan<- string) {
	defer close(commands)
	scan := bufio.NewScanner(in)
	for scan.Scan() {
		cmd := strings.TrimSpace(scan.Text())
		if cmd != "stop" && cmd != "status" {
			cmd = "unknown"
		}
		select {
		case <-ctx.Done():
			return
		case commands <- cmd:
		}
		if cmd == "stop" {
			return
		}
	}
	if scan.Err() != nil {
		select {
		case <-ctx.Done():
		case commands <- "error":
		}
	}
}
