package client

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"bge.invalid/engine/seat"
	"bge.invalid/engine/unstable/client/messages"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/wire"
)

// Output belongs to one invocation. Default pipes, relays and batch calls
// keep their original packets. --json opts into client-supplied fixes.
type Output struct {
	Human, JSON, Plain bool
	Lang, Command      string
	Request            wire.Request
	Catalog            Catalog
	bookRoot           string
	seatLookup         bool
}

func Options(args []string, out io.Writer) (Output, []string, bool) {
	terminal := isTerminal(out)
	o := Output{Plain: true, Lang: "en", Human: terminal || slices.Contains(args, "--human")}
	// Preserve the existing opt-in JSON guidance until the output mode
	// is known. Only a human screen uses region tags and persisted defaults.
	if os.Getenv("BGE_LANG") == "zh" {
		o.Lang = "zh"
	}
	wantsJSON := slices.Contains(args, "--json") || slices.Contains(args, "--json-stdin")
	var words []string
	selected := false
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		switch {
		case a == "--details":
			if !o.Plain {
				return o, nil, false
			}
			o.Plain = false
			o.Human = true
		case a == "--json":
			if o.JSON {
				return o, nil, false
			}
			o.JSON = true
		case a == "--lang" || strings.HasPrefix(a, "--lang="):
			value := strings.TrimPrefix(a, "--lang=")
			if a == "--lang" && len(args) > 0 {
				value, args = args[0], args[1:]
			}
			value = language(value)
			if selected || value == "" {
				if !selected && !wantsJSON {
					o.Lang = preferredLanguage(systemLanguage)
					o.Human = o.Human || len(words) == 0 || words[0] == "lang" || words[0] == "start" || words[0] == "play"
				}
				return o, nil, false
			}
			o.Lang, selected = value, true
		default:
			words = append(words, a)
			// Do not reinterpret a model's note or search terms as global flags.
			if words[0] == "turn" && (a == "note" || a == "find" || a == "--") {
				words = append(words, args...)
				args = nil
			}
		}
	}
	if len(words) > 0 {
		o.Command = words[0]
	}
	explicit := slices.Contains(words, "--human") && o.Command != "operator"
	if o.JSON && (explicit || !o.Plain) {
		return o, nil, false
	}
	// Batch invocation failures are machine replies too, including a
	// rejected --human combination. Preserve the original usage envelope.
	batch := slices.Contains(words, "--expand-first") || slices.Contains(words, "--preview-first")
	packet := o.JSON || batch || slices.Contains(words, "--json-stdin")
	o.Human = !batch && (explicit || !packet && (terminal || !o.Plain))
	// These commands always produce a person's screen, even if a terminal
	// application redirects their output. Machine exchanges never read preferences.
	screen := o.Human || len(words) == 0 || slices.Contains(words, "--help")
	switch o.Command {
	case "lang", "help", "start", "play":
		screen = true
	case "operator":
		// A bare operator command is a request for setup help. A running
		// operator can be piped into a harness that parses its announcements.
		screen = terminal || len(words) == 1 || slices.Contains(words, "--help")
		if !screen && !selected {
			o.Lang = "en"
		}
	case "turn":
		// A model's turn report is a text protocol even when piped.
		if !terminal && !slices.Contains(words, "--help") && !selected {
			o.Lang = "en"
			screen = false
		}
	}
	if !selected && screen && (!packet || o.Human) {
		o.Lang = preferredLanguage(systemLanguage)
	}
	return o, words, true
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// Unbound rejects even partial or invalid seat bindings. Never fall back
// to the installed edition after a failed attempt to use a pinned seat.
func Unbound() bool {
	for _, k := range []string{"BGE_ENDPOINT", "BGE_MATCH", "BGE_SEAT"} {
		if _, set := os.LookupEnv(k); set {
			return false
		}
	}
	_, err := os.Lstat(".bge-seat")
	return os.IsNotExist(err)
}

func (o Output) bindingFailure() string {
	if _, set := os.LookupEnv("BGE_ENDPOINT"); set {
		if _, err := os.Lstat(".bge-seat"); err == nil {
			return "NOT_YOURS.conflicting_endpoint"
		}
		return "NOT_YOURS.bad_env_endpoint"
	}
	if !Unbound() {
		return "NOT_YOURS.wrong_directory"
	}
	switch o.Command {
	case "play":
		return "NOT_YOURS.no_table_play"
	case "doctor":
		return "NOT_YOURS.no_table_doctor"
	case "pilot":
		return "NOT_YOURS.no_table_pilot"
	case "view":
		if o.Human {
			return "NOT_YOURS.no_table_view_human"
		}
	}
	return "NOT_YOURS.no_table_view"
}

func (o Output) Hint(out io.Writer, key string) {
	t := o.guidance("", key)
	separator := " "
	if o.seatLookup && t.Why == "" {
		separator = ""
	}
	var b page
	b.hint(t, separator)
	b.WriteTo(out)
}

func (b *page) hint(t messages.Text, separator string) {
	b.line("%s%s%s", t.What, separator, t.Why)
	for _, step := range t.Next {
		b.line("%s", step)
	}
}

func (o Output) NoBinding(out io.Writer) int {
	if o.Command == "pilot" {
		if _, err := seat.ResolveEndpoint(); err == nil {
			return o.Write(out, wire.Failure("NOT_YOURS"), "NOT_YOURS.pilot_on_principal")
		}
	}
	return o.Write(out, wire.Failure("NOT_YOURS"), o.bindingFailure())
}

func (o Output) Send(ctx context.Context, out io.Writer) int {
	c, err := seat.Dial(ctx)
	if errors.Is(err, transport.ErrBinding) {
		return o.NoBinding(out)
	}
	if err != nil {
		return o.Write(out, wire.Failure("INTERNAL"), "INTERNAL.table_stopped")
	}
	defer c.Close()
	return o.sendSeat(out, func(q wire.Request) wire.Response { return c.Do(ctx, q) })
}

// All follow-up reads stay on the original stream and its pinned edition.
func (o Output) sendSeat(out io.Writer, call func(wire.Request) wire.Response) int {
	r := call(o.Request)
	if o.Human && o.Plain && o.Request.Cmd == "rule" && o.Catalog != nil && !o.Request.Regex {
		if b, ok := o.searchSeat(r, call); ok {
			return writeResult(out, b, wire.ExitOK)
		}
	}
	if d, ok := r.Data.(wire.WhyData); ok && o.Human && o.Plain && len(d.RuleRef) > 0 {
		var b page
		if o.eventReason(&b, o.Request, call, false) {
			return writeResult(out, b.Bytes(), wire.ExitOK)
		}
		ref := d.RuleRef[0]
		if game := o.bookFor(ref); game != "" {
			result := call(wire.Request{V: wire.Version, Cmd: "rule", Game: game, Ref: ref})
			if data, ok := result.Data.(wire.RuleData); ok && data.Entry.Ref == ref {
				o.reason(&b, data, "", false)
				return writeResult(out, b.Bytes(), wire.ExitOK)
			}
		}
	}
	// Mark only this copy, after the seat answered. Local failures and
	// public book lookups also use Write, including with an empty root.
	o.seatLookup = o.Request.Cmd == "rule" || o.Request.Cmd == "why"
	return o.Write(out, r, "")
}

func (o Output) guidance(code, key string) messages.Text {
	if key == "" {
		key = code
		switch {
		case code == "USAGE" && o.seatLookup && o.Request.Regex && o.Request.Grep != nil:
			key = "USAGE.bad_grep_regex"
		case code == "USAGE":
			switch o.Command {
			case "view":
				key = "USAGE.view_missing_flags"
			case "pilot":
				key = "USAGE.pilot_no_args"
			case "play":
				key = "USAGE.play_no_args"
			case "table":
				key = "USAGE.table_bad_op"
			default:
				if known(o.Command) {
					key = "USAGE.command"
				} else {
					key = "USAGE.unknown_command"
				}
			}
		case code == "UNKNOWN_REF" && o.Request.Cmd == "why":
			if o.Request.EventID != 0 {
				key = "UNKNOWN_REF.why_event_missing"
			} else {
				key = "UNKNOWN_REF.why_ref_missing"
			}
		case code == "UNKNOWN_REF" && o.Request.Cmd == "rule":
			key = "UNKNOWN_REF.rule_not_found"
		case code == "NOT_YOURS" && o.Command == "pilot":
			key = "NOT_YOURS.takeover_or_revoked"
		case code == "NOT_YOURS" && o.Request.Cmd == "new":
			key = "NOT_YOURS.new_denied_on_operator_grant"
		case code == "NOT_YOURS" && o.Request.Channel != "":
			key = "NOT_YOURS.channel_not_member"
		case code == "NOT_YOURS" && o.Request.Basis != "":
			key = "NOT_YOURS.wrong_basis_name"
		case code == "NOT_YOURS" && o.Request.Match != "" && o.Request.Seat != "":
			key = "NOT_YOURS.wrong_match_or_seat"
		case code == "UNSUPPORTED" && o.Command == "doctor" && o.Request.Game != "":
			key = "UNSUPPORTED.doctor_unknown_game"
		case code == "UNSUPPORTED" && o.Command == "rule":
			key = "UNSUPPORTED.rule_unknown_game"
		}
	}
	t, _ := o.lookupGuidance(key)
	return t
}

// Report title overrides so a public book can keep the title's own advice.
func (o Output) lookupGuidance(key string) (text messages.Text, fromTitle bool) {
	if o.seatLookup && o.Request.Cmd == "rule" && !wire.ValidID(o.Request.Game) {
		return messages.Lookup(o.Lang, "USAGE.command", map[string]string{"command": "rule"}), false
	}
	fields := map[string]string{"command": o.Command, "match": o.Request.Match, "seat": o.Request.Seat, "game": o.Request.Game}
	if o.Catalog != nil {
		if t, ok := o.Catalog.Message(o.Lang, key, fields); ok {
			return t, true
		}
	}
	lookup := messages.Lookup
	if o.JSON {
		lookup = messages.Program
	}
	t := lookup(o.Lang, key, fields)
	if o.seatLookup {
		t = o.pinnedHints(key, t)
	}
	// Only change the built-in rule steps. Provider fixes and title
	// messages can contain their own flags, quoting and prose.
	if o.Human && o.Plain && (o.Request.Cmd == "rule" || o.Request.Cmd == "why") {
		for i, step := range t.Next {
			switch step {
			case "bge rule DEMO", "bge rule DEMO 1", "bge rule DEMO --grep Finish":
				t.Next[i] = o.ruleLink(strings.Replace(step, "DEMO", "demo", 1))
			case "bge rule demo", "bge rule " + o.Request.Game, "bge rule " + o.Request.Game + " --grep=":
				t.Next[i] = o.ruleLink(step)
			}
		}
	}
	return t, false
}

func (o Output) pinnedHints(key string, t messages.Text) messages.Text {
	q := o.Request
	switch key {
	case "UNKNOWN_REF.rule_not_found", "EMPTY.rule_grep", "USAGE.bad_grep_regex":
		// Contents is offline only. An empty literal matches up to ten
		// entries without guessing a selector or quoting user text.
		demo := strings.EqualFold(q.Game, "demo")
		if key != "USAGE.bad_grep_regex" {
			t.Why = "" // The offline text promises a full directory.
			if o.Human && o.Plain {
				if demo {
					t.Why = o.line("RULE.seat_finish")
				} else {
					t.Why = o.line("RULE.seat_list")
				}
			}
		}
		t.Next = []string{"bge rule " + q.Game + " --grep="}
		if demo {
			t.Next[0] = "bge rule DEMO --grep Finish"
		}
	case "UNSUPPORTED.rule_unknown_game":
		t.Why, t.Next = "", []string{"bge rule --help"}
	case "UNKNOWN_REF.why_ref_missing":
		// A why request has no game. Look for citations on the same
		// seat's detailed view instead of guessing from the failed ref.
		t.Why, t.Next = "", []string{"bge why --help"}
		if wire.ValidID(q.Match) && wire.ValidID(q.Seat) {
			t.Next[0] = "bge view -m " + q.Match + " -s " + q.Seat + " --details"
		}
	}
	return t
}

// Copy the rejection before adding presentation text. Never replace a
// provider's own fixes or feed client advice back to the authority.
func (o Output) guided(r wire.Response, key string) wire.Response {
	if r.Reject == nil || !o.Human && !o.JSON {
		return r
	}
	e := *r.Reject
	if key == "" && e.Code == "UNKNOWN_REF" && o.Request.Cmd == "rule" && len(e.Fix) > 0 {
		key = "UNKNOWN_REF.rule_ambiguous"
	}
	t := o.guidance(e.Code, key)
	if o.Human {
		if e.Message == wire.Failure(e.Code).Reject.Message || o.Plain && o.Lang == "zh" && (e.Message == "That choice is unavailable." || e.Message == "Ambiguous rule reference.") {
			e.Message = ""
		}
		e.Message = strings.TrimSpace(e.Message + " " + t.What + " " + t.Why)
	}
	if len(e.Fix) == 0 {
		e.Fix = t.Next
		// A creator is already bound. The private starter would refuse
		// this shell, and correcting the setup needs a fresh command ID.
		if e.Code == "INVALID_CONFIG" && o.Request.Cmd == "new" && o.Request.Game == "DEMO" {
			e.Fix = []string{"bge new --help"}
		}
	}
	r.Reject = &e
	return r
}

func (o Output) status(r wire.Response) wire.Response {
	key := ""
	switch d := r.Data.(type) {
	case wire.ViewData:
		if terminal(r) {
			key = "TERMINAL.view_game_over"
		} else if len(d.View.Prompts) == 0 && len(r.Now.WaitingOn) > 0 {
			key = "WAIT.view_waiting_on_other"
		}
	case wire.GrepData:
		if len(d.Hits) == 0 && o.Request.Game != "" {
			key = "EMPTY.rule_grep"
		}
	case wire.LogData:
		if len(d.Events) == 0 {
			key = "EMPTY.log_page"
		}
	case wire.WaitData:
		if d.TimedOut {
			key = "WAIT.timeout"
		}
	}
	if key != "" {
		t := o.guidance("", key)
		r.Next = append(slices.Clone(r.Next), t.What)
		if !o.seatLookup || t.Why != "" {
			r.Next = append(r.Next, t.Why)
		}
		r.Next = append(r.Next, t.Next...)
	}
	return r
}

// Translate a person's words locally, but keep both searches on the
// original authenticated connection. Never open an unpinned book here.
func (o Output) searchSeat(r wire.Response, call func(wire.Request) wire.Response) ([]byte, bool) {
	q := o.Request
	query := ""
	if d, ok := r.Data.(wire.GrepData); ok && q.Grep != nil && (len(d.Hits) == 0 || hasHan(*q.Grep)) {
		query = *q.Grep
	}
	if r.Reject != nil && r.Reject.Code == "UNKNOWN_REF" && len(r.Reject.Fix) == 0 && wordsOnly(q.Ref) {
		query = q.Ref
	}
	if query == "" {
		return nil, false
	}
	terms := o.Catalog.Terms(o.bookRoot, q.Game, query)
	if len(terms) == 0 {
		return nil, false
	}
	pattern := "(?i)" + regexp.QuoteMeta(strings.Join(terms, " "))
	q.Ref, q.Grep, q.Regex = "", &pattern, true
	reply := call(q)
	if d, ok := reply.Data.(wire.GrepData); ok && len(d.Hits) > 0 {
		var b page
		o.search(&b, d.Hits, nil, terms)
		return b.Bytes(), true
	}
	return nil, false
}
