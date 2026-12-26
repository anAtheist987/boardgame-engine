package client

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"bge.invalid/engine/kernel/wire"
	bound "bge.invalid/engine/seat"
	"bge.invalid/engine/unstable/transport"
)

// Play uses the binding present at entry. Never resolve it again, including
// after losing the reply to a write.
func Play(ctx context.Context, args []string, in io.Reader, out io.Writer) int {
	return Output{Human: true, Command: "play"}.Play(ctx, args, in, out)
}

func (o Output) Play(ctx context.Context, args []string, in io.Reader, out io.Writer) int {
	if slices.Equal(args, []string{"--help"}) {
		if o.Lang == "zh" {
			return writeResult(out, []byte(o.helpIn("play")), wire.ExitOK)
		}
		return writeResult(out, []byte(playHelp), wire.ExitOK)
	}
	flags, pos, ok := split(args)
	match, seat := flags["-m"], flags["-s"]
	if !ok || len(pos) != 0 || len(flags) != 2 || !wire.ValidID(match) || !wire.ValidID(seat) {
		return o.Write(out, wire.Failure("USAGE"), "USAGE.play_no_args")
	}
	ep, err := bound.ResolveEndpoint()
	if err != nil {
		return o.NoBinding(out)
	}
	call := func(ctx context.Context, req wire.Request) wire.Response {
		c, err := transport.Dial(ctx, ep)
		if err != nil {
			return wire.Failure("INTERNAL")
		}
		defer c.Close()
		return c.Call(ctx, req)
	}
	return (&session{ctx: ctx, match: match, seat: seat, out: out, call: call, output: o}).run(in)
}

type session struct {
	output        Output
	local         bool
	solo          bool
	firstQuestion bool
	again         bool
	lastEvent     int64
	ctx           context.Context
	match, seat   string
	out           io.Writer
	call          bound.Handler

	view          wire.ViewData
	rev, logAfter int64
	ref           string
	trail         []choice
	pending       *confirmation
	uncertain     bool
	gameOver      bool
	done          bool
	exit          int
	// Only already-validated, visible information is available to d.
	lastRead, lastWrite []byte
	lastChoice          string
}

// Keep the exact review and its frozen request together. Clearing the
// choice also retires the display, including after a changed revision.
type confirmation struct {
	packet []byte
	review []byte
	label  string
}

func play(ctx context.Context, match, seat string, in io.Reader, out io.Writer, call bound.Handler) int {
	return (&session{ctx: ctx, match: match, seat: seat, out: out, call: call, output: Output{Human: true}}).run(in)
}

// PlayLocal keeps the final view open for questions in the same window.
func (o Output) PlayLocal(ctx context.Context, match, seat string, in io.Reader, out io.Writer, call bound.Handler, first bool) (int, bool) {
	s := &session{ctx: ctx, match: match, seat: seat, out: out, call: call, local: true, solo: true, firstQuestion: first, output: o}
	code := s.run(in)
	return code, s.again
}

func (s *session) hint(key string) {
	s.output.Hint(s.out, key)
}

func (s *session) run(in io.Reader) int {
	ctx := s.ctx
	s.output.Request.Match, s.output.Request.Seat = s.match, s.seat
	s.refresh(true)
	reader := bufio.NewReaderSize(in, wire.MaxRequestBytes+2)
	for !s.done && ctx.Err() == nil {
		s.prompt()
		if s.done {
			break
		}
		line, err := readChoice(ctx, reader)
		if err != nil || ctx.Err() != nil {
			// In particular, never act on a partial confirmation at EOF.
			if err != io.EOF {
				s.exit = wire.ExitInternal
			}
			break
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if strings.IndexFunc(line, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			s.tell("PLAY.control_chars")
			continue
		}
		s.input(strings.Trim(line, " "))
	}
	if s.uncertain {
		if s.output.Plain {
			s.tell("TURN.check")
			return wire.ExitInternal
		}
		s.say("OUTCOME_UNKNOWN. Your move may already be committed. The retry request is lost.")
		s.say("Reconnect and check view and log before making another move.")
		return wire.ExitInternal
	}
	if ctx.Err() != nil {
		return wire.ExitInternal
	}
	return s.exit
}

// The input belongs to the caller. Never close stdin, or start a second
// read after cancellation. A blocked Read on an arbitrary io.Reader can
// outlive Play until its owner supplies data or closes the stream.
func readChoice(ctx context.Context, reader *bufio.Reader) (string, error) {
	read := func() (string, error) {
		line, err := reader.ReadSlice('\n')
		return string(line), err
	}
	if ctx.Done() == nil {
		return read()
	}
	type result struct {
		line string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := read()
		ch <- result{line, err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-ch:
		return r.line, r.err
	}
}

func (s *session) print(b []byte) {
	if writeResult(s.out, b, wire.ExitOK) != wire.ExitOK {
		s.done, s.exit = true, wire.ExitInternal
	}
}

func (s *session) say(format string, a ...any) {
	var b page
	b.line(format, a...)
	s.print(b.Bytes())
}

func (s *session) prompt() {
	if s.output.Plain {
		if s.firstQuestion && len(s.view.View.Prompts) > 0 {
			s.say("%s", s.output.trial().enter)
			s.firstQuestion = false
		}
		switch {
		case s.uncertain:
			s.tell("TURN.retry")
		case s.pending != nil:
			s.tell("TURN.confirm")
		case s.gameOver && len(s.trail) == 0 && (s.local || len(s.view.Controls) > 0):
			s.tell("TURN.finished_menu")
		case len(s.trail) > 0 || len(s.view.View.Prompts)+len(s.view.Controls) > 0:
			s.tell("TURN.menu")
		default:
			s.tell("TURN.rest")
		}
		return
	}
	rule := "r REF rule"
	if ruleGame(s.ref) != "" {
		rule = "r rule / why"
	}
	switch {
	case s.uncertain:
		s.say("Enter retry to resend the exact same request. Quitting with q discards the in-memory retry.")
	case s.pending != nil:
		s.say("Confirm this choice? y submit / n back / d review / i inspect / %s / q quit", rule)
	case len(s.trail) > 0:
		s.say("Enter a choice / d details / i inspect / b back / cancel / %s / l log / v refresh / ? help / q quit", rule)
	case s.gameOver:
		s.say("Choose a listed control / %s / l log / v refresh / ? help / q quit", rule)
	case len(s.view.View.Prompts) == 0 && len(s.view.Controls) > 0:
		s.say("Waiting. Choose a control / w [seconds] wait / v refresh / %s / ? help / q quit", rule)
	case len(s.view.View.Prompts) == 0:
		s.say("Waiting. w [seconds] wait / v refresh / l log / %s / ? help / q quit", rule)
	default:
		s.say("Choose a prompt or control / %s / l log / w [seconds] wait / v refresh / ? help / q quit", rule)
	}
}

func (s *session) input(line string) {
	switch line {
	case "q", "quit":
		s.done = true
		return
	case "?", "help", "h", "+":
		s.print([]byte(s.keyHelp(line == "+")))
		return
	}
	if s.uncertain {
		if line == "retry" {
			s.submit()
		} else {
			s.tell("PLAY.pending")
		}
		return
	}
	if s.output.Plain && line == "wh" {
		s.tell("TURN.suggest_why")
		return
	}
	if s.output.Plain && s.pending == nil && (line == "y" || line == "yes") {
		s.tell("TURN.number")
		return
	}
	cmd, arg, _ := strings.Cut(line, " ")
	arg = strings.TrimSpace(arg)
	switch cmd {
	case "i":
		s.inspectPieces(arg)
		return
	case "d", "details":
		s.details(arg)
		return
	case "r", "rule":
		s.readRule(arg, false)
		return
	case "why":
		if arg == "" && s.output.Plain && s.lastEvent > 0 && s.pending == nil {
			arg = strconv.FormatInt(s.lastEvent, 10)
		}
		if arg == "" {
			s.readRule("", true)
			return
		}
		s.inspect(cmd, arg)
		return
	case "l", "log", "w", "wait":
		s.inspect(cmd, arg)
		return
	}
	switch line {
	case "v", "view", "refresh":
		s.refresh(true)
	case "c", "cancel", "取消":
		s.menu()
	case "b", "back":
		s.back()
	case "u", "undo", "a", "amend":
		if s.pending == nil {
			for i, c := range s.view.Controls {
				if line == c.Kind || line == c.Kind[:1] {
					s.open(len(s.view.View.Prompts) + i)
					return
				}
			}
		}
		s.tell("PLAY.unavailable")
	default:
		switch {
		case s.pending != nil:
			switch line {
			case "y", "yes":
				s.submit()
			case "n", "no":
				s.back()
			default:
				if s.output.Plain {
					s.tell("TURN.misheard")
				} else {
					s.hint("PLAY.confirm")
				}
			}
		case len(s.trail) > 0:
			s.choose(line)
		default:
			count := len(s.view.View.Prompts) + len(s.view.Controls)
			restart := s.local && s.gameOver && s.output.Plain
			if restart {
				count++
			}
			i, ok := index(line, count)
			if !ok {
				if !s.onlyOne(line, count) {
					s.tell("PLAY.choose")
				}
				return
			}
			if restart {
				if i == 0 {
					s.again, s.done = true, true
					return
				}
				i--
			}
			s.open(i)
		}
	}
}

// Filter the current projection only. A zone's owner does not confer
// ownership of its contents. Never join entities by text or guessed IDs.
func (s *session) inspectPieces(kind string) {
	if kind != "" && !wire.ValidID(kind) {
		s.tell("PLAY.inspect_kind")
		return
	}
	var b page
	if s.output.Plain && kind != "" {
		b.line("%s", s.output.line("TURN.inspect", "{kind}", kind))
	} else if s.output.Plain && s.solo {
		b.line("%s", s.output.line("TURN.self_owner"))
	} else if s.output.Plain {
		b.line("%s", s.output.line("TURN.owner", "{seat}", s.seat))
	} else if kind == "" {
		b.line("Listed owner %s and visible tracks  |  revision %d", s.seat, s.rev)
	} else {
		b.line("Visible kind %s and tracks  |  revision %d", kind, s.rev)
	}
	v := s.view.View
	selected := wire.View{Tracks: v.Tracks}
	for _, e := range v.Entities {
		if kind == "" && e.Owner != nil && *e.Owner == s.seat || kind != "" && e.Kind == kind {
			selected.Entities = append(selected.Entities, e)
		}
	}
	if len(selected.Entities) == 0 {
		b.line("%s", s.output.line("PLAY.empty"))
	}
	if s.output.Plain {
		b.lang = s.output.Lang
	}
	b.view(selected)
	s.print(b.Bytes())
}

func integer(text string) (int64, bool) {
	n, err := strconv.ParseInt(text, 10, 64)
	return n, err == nil && n >= -wire.MaxInt && n <= wire.MaxInt && strconv.FormatInt(n, 10) == text
}

func index(text string, count int) (int, bool) {
	n, ok := integer(text)
	return int(n) - 1, ok && n >= 1 && n <= int64(count)
}

func (s *session) request(cmd string) wire.Request {
	return wire.Request{V: wire.Version, Cmd: cmd, Match: s.match, Seat: s.seat}
}

func (s *session) exchange(req wire.Request) wire.Response {
	if s.done || s.ctx.Err() != nil {
		return wire.Failure("INTERNAL")
	}
	r := s.call(s.ctx, req)
	if !bound.Matches(req, r) || req.IsWrite() && r.OK && r.Rev <= s.rev {
		if req.IsWrite() {
			return wire.Failure("OUTCOME_UNKNOWN")
		}
		return wire.Failure("PROVIDER_FAULT")
	}
	if !r.OK {
		if r.Reject.Code == "NOT_YOURS" {
			return wire.Failure("NOT_YOURS")
		}
		return r
	}
	// Validate every embedded view before rendering even its guidance.
	var v wire.View
	switch d := r.Data.(type) {
	case wire.ViewData:
		v = d.View
		seen := map[string]bool{}
		for _, c := range d.Controls {
			if (c.Kind != "undo" && c.Kind != "amend") || seen[c.Kind] || c.Basis != fmt.Sprintf("ctl.%s@%d", c.Kind, r.Rev) {
				return wire.Failure("PROVIDER_FAULT")
			}
			seen[c.Kind] = true
		}
	case wire.WaitData:
		v = d.View
	case wire.WriteData:
		v = d.View
	case wire.RuleData:
		return r // positionless
	default:
		if r.Rev < s.rev {
			return wire.Failure("PROVIDER_FAULT")
		}
		return r
	}
	for _, p := range v.Prompts {
		if p.Seat != s.seat {
			return wire.Failure("NOT_YOURS")
		}
		if p.ID == "ctl.undo" || p.ID == "ctl.amend" || !wire.ValidBasis(basis(p)) || terminal(r) {
			return wire.Failure("PROVIDER_FAULT")
		}
	}
	if r.Rev < 1 || r.Rev < s.rev {
		return wire.Failure("PROVIDER_FAULT")
	}
	return r
}

func basis(p wire.Prompt) string { return fmt.Sprintf("%s@%d", p.ID, p.Ver) }

func terminal(r wire.Response) bool {
	return slices.Equal(r.Now.Where, []string{"terminal"})
}

func (s *session) cite(refs wire.Refs) {
	if len(refs) > 0 {
		s.ref = refs[0]
	}
}

func (s *session) fail(r wire.Response) {
	key := ""
	if !s.local && r.Reject.Code == "INTERNAL" {
		key = "INTERNAL.table_stopped"
	}
	s.display(r, key)
	s.done, s.exit = true, r.ExitCode()
}

func (s *session) refresh(auto bool) {
	s.trail, s.pending, s.ref = nil, nil, ""
	r := s.exchange(s.request("view"))
	if !r.OK {
		s.fail(r)
		return
	}
	if r.Rev != s.rev {
		s.lastWrite = nil
		s.lastChoice = ""
	}
	s.lastRead = nil
	s.rev, s.view, s.gameOver = r.Rev, r.Data.(wire.ViewData), terminal(r)
	for _, prompt := range s.view.View.Prompts {
		if slices.Contains(prompt.RuleRef, trialRule) {
			s.solo = true
		}
	}
	if s.output.Plain {
		s.present(auto)
		return
	}
	var b page
	b.line("Match %s  |  seat %s  |  revision %d", s.match, s.seat, r.Rev)
	if !s.gameOver {
		b.list("Where", r.Now.Where)
		b.list("Waiting", r.Now.WaitingOn)
	}
	b.position(s.view)
	s.print(b.Bytes())
	if s.gameOver {
		if s.local {
			s.hint("TERMINAL.play_game_over")
		} else {
			s.say("Game over (terminal).")
		}
		if !s.local && len(s.view.Controls) == 0 {
			s.done = true
		}
	} else if len(s.view.View.Prompts) == 0 && len(r.Now.WaitingOn) > 0 {
		s.tell("PLAY.wait_turn")
	} else if len(s.view.View.Prompts) > 0 {
		s.cite(s.view.View.Prompts[0].RuleRef)
		if auto && len(s.view.View.Prompts) == 1 {
			s.open(0)
		}
	}
}

// A stale read invalidates the whole selection. If opening the root
// itself fails, leave the refreshed menu open to bound automatic reads.
func (s *session) accepted(r wire.Response) bool {
	if r.OK && r.Rev == s.rev {
		return true
	}
	if !r.OK && (r.ExitCode() == wire.ExitNotYours || r.ExitCode() == wire.ExitInternal) {
		s.fail(r)
		return false
	}
	if !r.OK {
		s.display(r, "")
		s.cite(r.Reject.RuleRef)
	}
	if r.OK || r.ExitCode() == wire.ExitStaleBasis || r.Rev > s.rev || r.Reject.Code == "BAD_CURSOR" {
		if s.output.Plain {
			s.tell("TURN.refresh")
		} else {
			s.say("The position changed. Clearing your selection and refreshing the view.")
		}
		s.rev = max(s.rev, r.Rev)
		s.refresh(len(s.trail) > 0)
		if !r.OK {
			s.cite(r.Reject.RuleRef)
		}
	}
	return false
}

func (s *session) menu() {
	s.trail, s.pending, s.ref = nil, nil, ""
	if len(s.view.View.Prompts) > 0 {
		s.cite(s.view.View.Prompts[0].RuleRef)
	}
	var b page
	if s.output.Plain {
		s.lastRead = nil
		s.output.position(&b, s.view, true, s.local && s.gameOver)
	} else {
		b.position(s.view)
	}
	s.print(b.Bytes())
}

func (s *session) readRule(ref string, why bool) {
	// A reopened final position has no decision. Use only its visible log,
	// never the original creation response or a guessed title/section.
	if s.output.Plain && s.gameOver && s.local && ref == "" && s.ref == "" {
		req := s.request("log")
		after := int64(0)
		req.After, req.Limit = &after, 200
		r := s.exchange(req)
		if !s.accepted(r) {
			return
		}
		events := r.Data.(wire.LogData).Events
		if len(events) > 0 && len(events) < 200 {
			s.cite(events[len(events)-1].Event.RuleRef)
		}
	}
	if ref == "" {
		ref = s.ref
	}
	game := s.output.bookFor(ref)
	if s.output.Plain && game == "BGE" {
		s.tell("RULE.control")
		return
	}
	if game == "" {
		if s.output.Plain {
			s.tell("TURN.norule")
			return
		}
		s.say("Enter r followed by a full rule reference from the view or log.")
		return
	}
	r := s.exchange(wire.Request{V: wire.Version, Cmd: "rule", Game: game, Ref: ref})
	if !r.OK && r.ExitCode() == wire.ExitNotYours {
		s.fail(r)
		return
	}
	if s.output.Plain && r.OK && why {
		s.lastRead = report(r)
		var b page
		caption := s.caption()
		if ref != s.ref {
			caption = ""
		}
		s.output.reason(&b, r.Data.(wire.RuleData), caption, true)
		s.print(b.Bytes())
		return
	}
	// A failed lookup cannot replace the current decision or its citation.
	s.display(r, "")
}

var waitSeconds = regexp.MustCompile("^[0-9]{1,2}(\\.[0-9]{1,3})?$")

func (s *session) inspect(cmd, arg string) {
	n, ok := integer(arg)
	var req wire.Request
	switch cmd {
	case "w", "wait":
		if s.solo {
			s.tell("PLAY.solo")
			return
		}
		if arg == "" {
			arg = "1.5"
		}
		wait, err := time.ParseDuration(arg + "s")
		if !waitSeconds.MatchString(arg) || err != nil || wait < time.Millisecond || wait > 60*time.Second {
			s.tell("PLAY.seconds_range")
			return
		}
		req = s.request("wait")
		rev := s.rev
		req.After, req.Timeout = &rev, wait.Milliseconds()
		if wait == time.Second {
			s.tell("PLAY.one_second")
		} else {
			s.say("%s", s.output.line("PLAY.seconds", "{seconds}", arg))
		}
	case "l", "log":
		if arg == "" {
			n, ok = s.logAfter, true
		}
		if !ok || n < 0 {
			s.tell("PLAY.log")
			return
		}
		req = s.request("log")
		req.After, req.Limit = &n, 50
	case "why":
		if !ok || n < 1 {
			s.tell("PLAY.why")
			return
		}
		req = s.request("why")
		req.EventID = n
	}
	r := s.exchange(req)
	if !r.OK {
		// As in readRule, keep the current choice and citation on a missing edition.
		if cmd == "why" && r.Reject.Code == "RULES_PINNED" {
			s.display(r, "")
			return
		}
		if cmd == "why" && r.Reject.Code == "UNKNOWN_REF" {
			if s.output.Plain {
				s.lastRead = report(r)
				msg := s.output.guidance("", "UNKNOWN_REF.why_event_missing")
				s.say("%s %s", msg.What, msg.Why)
				s.tell("TURN.rest")
			} else {
				s.display(r, "UNKNOWN_REF.event")
			}
			return
		}
		s.accepted(r)
		return
	}
	switch d := r.Data.(type) {
	case wire.LogData:
		if len(d.Events) > 0 && !s.output.Plain {
			s.say("For the last event on this page, enter why %d.", d.Events[len(d.Events)-1].EventID)
		}
		s.logAfter = d.After
		s.display(r, "")
	case wire.WhyData:
		if s.output.Plain && req.EventID > 0 {
			var b page
			explained := s.output.eventReason(&b, req, s.exchange, true)
			if b.Len() > 0 {
				s.print(b.Bytes())
			}
			if explained {
				s.lastRead = report(r)
				if len(d.RuleRef) > 0 && s.output.bookFor(d.RuleRef[0]) != "BGE" {
					s.cite(d.RuleRef)
				}
				break
			}
			// Use the cited passage, never the current selection as the cause.
			if len(d.RuleRef) > 0 {
				s.readRule(d.RuleRef[0], true)
			}
			break
		}
		s.cite(d.RuleRef)
		if !s.output.Plain {
			s.print(report(r))
		}
		if (s.local || s.output.Plain) && len(d.RuleRef) > 0 {
			s.readRule("", true)
		}
	case wire.WaitData:
		if d.TimedOut {
			s.tell("PLAY.timeout")
		}
	default:
		s.display(r, "")
	}
	if req.Cmd == "wait" || r.Rev > s.rev {
		s.rev = r.Rev
		s.refresh(true)
	}
}
