package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/seat/pilot"
	"bge.invalid/engine/unstable/client/messages"
)

// WritePilot reports the process outcome to its seat harness. Never serialize
// the driver result, a pending request, telemetry or server-supplied fix text.
func WritePilot(out io.Writer, r pilot.Result) int {
	return Output{Command: "pilot"}.Pilot(out, r)
}

// WritePilotHuman reports the same public summary and exit as WritePilot.
func WritePilotHuman(out io.Writer, r pilot.Result) int {
	return Output{Command: "pilot", Human: true}.Pilot(out, r)
}

func (o Output) Pilot(out io.Writer, r pilot.Result) int {
	human := o.Human
	if r.Pending != nil || r.Reason == "uncertain" {
		// A failed retry can hide a durable write, even after revocation.
		r = pilot.Result{Count: r.Count, Wake: pilot.Wake{Reason: "uncertain", Code: "OUTCOME_UNKNOWN"}}
	}
	if r.Code == "NOT_YOURS" {
		return o.Write(out, wire.Failure("NOT_YOURS"), "NOT_YOURS.takeover_or_revoked")
	}
	exit := wire.ExitCode(r.Code)
	if r.Reason == "cancelled" {
		exit = wire.ExitInternal
	}
	if human {
		var b bytes.Buffer
		fmt.Fprintf(&b, o.line("PILOT.stopped")+"\n", escaped(r.Reason), r.Count)
		if r.Reason == "uncertified" {
			b.WriteString(o.line("PLAY.privacy") + "\n")
		}
		if r.Reason == "uncertain" && o.Lang != "zh" {
			b.WriteString("The move may already be committed. Check view and log before running again.\n")
		}
		for _, item := range []struct{ label, text string }{
			{o.line("PILOT.code"), r.Code}, {o.line("PILOT.basis"), r.Basis}, {o.line("PILOT.stop"), r.Stop},
			{o.line("PILOT.suggestions"), strings.Join(r.Suggestions, ", ")},
		} {
			if item.text != "" {
				fmt.Fprintln(&b, item.label, escaped(item.text))
			}
		}
		key := r.Code
		if key == "" {
			switch r.Reason {
			case "limit":
				key = "PILOT.limit_confirmed"
			case "terminal":
				key = "PILOT.terminal"
			case "uncertified", "waiting", "choice", "decision":
				key = "PILOT.uncertified_or_waiting"
			}
		}
		if key != "" {
			o.Hint(&b, key)
		}
		return writeResult(out, b.Bytes(), exit)
	}
	summary := struct {
		Reason      string   `json:"reason"`
		Count       int      `json:"count"`
		Code        string   `json:"code,omitempty"`
		Basis       string   `json:"basis,omitempty"`
		Stop        string   `json:"stop,omitempty"`
		Suggestions []string `json:"suggestions,omitempty"`
	}{r.Reason, r.Count, r.Code, r.Basis, r.Stop, r.Suggestions}
	b, err := wire.Canonical(summary)
	if err != nil {
		return Write(out, wire.Failure("INTERNAL"), false)
	}
	return writeResult(out, append(b, '\n'), exit)
}

const privacyWarning = "Warning! Privacy is uncertified. Use only for isolated tests or cooperative demos.\n"

// Write buffers a complete result before touching stdout. No raw transport
// bytes or diagnostics reach either rendering.
func Write(out io.Writer, resp wire.Response, human bool) int {
	return Output{Human: human}.Write(out, resp, "")
}

func (o Output) Write(out io.Writer, resp wire.Response, key string) int {
	resp = o.guided(resp, key)
	human := o.Human
	var b []byte
	var err error
	if human {
		if !resp.OK && resp.Reject == nil || resp.OK && (resp.Data == nil || resp.Reject != nil) {
			resp = wire.Failure("INTERNAL")
		}
		if o.Plain {
			return writeResult(out, o.screen(resp), resp.ExitCode())
		}
		if resp.OK {
			resp = o.status(resp)
		}
		original := resp.Data
		resp.Data = o.detailedTitles(original)
		b = report(resp)
		if d, ok := original.(wire.RuleData); ok && d.Entry.Ref != trialRule {
			var footer page
			o.ruleFooter(&footer, d.Entry, d.Entry.Text)
			b = append(b, footer.Bytes()...)
		}
		// Only one-shot reports need a shell command. In play, r uses the
		// same validated primary citation without leaving the decision.
		if e := resp.Reject; e != nil && resp.Links.Rule == "" && len(e.RuleRef) > 0 {
			if game := ruleGame(e.RuleRef[0]); game != "" && game != "BGE" {
				b = fmt.Appendf(b, "Read the rule with\n  bge rule %s %s --human\n", game, e.RuleRef[0])
			}
		}
	} else {
		b, err = wire.Canonical(resp)
		b = append(b, '\n')
	}
	if err != nil {
		resp = wire.Failure("INTERNAL")
		b, _ = json.Marshal(resp)
		b = append(b, '\n')
	}
	return writeResult(out, b, resp.ExitCode())
}

// The wire reference alphabet excludes whitespace and shell metacharacters
// that could turn a reference into another argument or command.
func ruleGame(ref string) string {
	game, _, _ := strings.Cut(ref, ":")
	if !wire.ValidRef(ref) || !wire.ValidID(game) {
		return ""
	}
	return game
}

func writeResult(out io.Writer, b []byte, exit int) int {
	if n, err := out.Write(b); err != nil || n != len(b) {
		return wire.ExitInternal
	}
	return exit
}

// Each line has one trusted terminator. Escape controls (including C1,
// bidi overrides and Unicode line separators) even in titles and hints.
type page struct {
	bytes.Buffer
	lang string
}

// Technical reports use the default labels. Player views use the selected
// language, preserving every projected ID, value and message verbatim.
func (b *page) text(key string) string { return messages.Line(b.lang, key) }

func escaped(s string) string {
	if strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		} else {
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
		}
	}
	return b.String()
}

func (b *page) line(format string, args ...any) {
	b.WriteString(escaped(fmt.Sprintf(format, args...)))
	b.WriteByte('\n')
}

func (b *page) list(label string, items []string) {
	if len(items) > 0 {
		b.line("%-9s%s", label, strings.Join(items, ", "))
	}
}

func report(r wire.Response) []byte {
	var b page
	status := "OK"
	if !r.OK {
		status = r.Reject.Code
	}
	if r.Replayed {
		status += "  |  replayed"
	}
	b.line("%s  |  revision %d", status, r.Rev)
	if e := r.Reject; e != nil {
		b.line("%s", e.Message)
		if e.Slot != nil {
			b.line("Slot     %s", *e.Slot)
		}
		b.list("Rules", e.RuleRef)
		for _, fix := range e.Fix {
			b.line("Try      %s", fix)
		}
	}
	if c := r.Receipt; c != nil {
		b.line("Receipt  %s at revision %d, events %d-%d", c.CommandID, c.Rev, c.Events[0], c.Events[1])
		b.line("View     %s", c.ViewHash)
	}
	if len(r.Now.Where) > 0 {
		b.line("Where    %s", strings.Join(r.Now.Where, " / "))
	}
	b.list("Yours", r.Now.Yours)
	b.list("Waiting", r.Now.WaitingOn)
	if r.OK {
		b.data(r.Data)
	}
	if r.Links.Rule != "" {
		b.line("Rule     %s", r.Links.Rule)
	}
	if r.Links.View != "" {
		b.line("View     %s", r.Links.View)
	}
	for _, next := range r.Next {
		b.line("Next     %s", next)
	}
	return b.Bytes()
}

func (b *page) data(data wire.Data) {
	switch d := data.(type) {
	case wire.ViewData:
		b.line("Privacy  %s", d.Privacy)
		b.position(d)
	case wire.ExpandData:
		b.node(d.Node)
		if d.Node.Cursor != nil {
			b.line("More     cursor %s", *d.Node.Cursor)
		}
	case wire.PreviewData:
		b.line("Preview only. Nothing has been submitted.")
		if d.Irreversible {
			b.line("This move is irreversible. Once committed, it cannot be undone.")
		} else {
			b.line("The preview shows no irreversible step. Later moves may still make undo unavailable.")
		}
		if len(d.Events) == 0 {
			b.line("No visible events in this preview.")
		}
		for _, e := range d.Events {
			b.event("  ", e)
		}
		if d.Stop != nil {
			b.line("Preview stops here (%s). Further consequences are unknown.", d.Stop.Reason)
			b.references(d.Stop.RuleRef)
		} else {
			b.line("Preview complete.")
		}
	case wire.WriteData:
		b.stream(d.Events)
		b.view(d.View)
	case wire.LogData:
		b.stream(d.Events)
		b.line("Log      %d events, continue after %d", len(d.Events), d.After)
	case wire.WaitData:
		if d.TimedOut {
			b.line("No update arrived before the timeout. Here is the latest view.")
		} else {
			b.line("Wait ended.")
		}
		b.view(d.View)
	case wire.DoctorData:
		b.line(b.text("VIEW.checks"), d.Version, len(d.Checks))
		for _, c := range d.Checks {
			b.line(b.text("VIEW.check"), c.ID, c.OK, c.Code)
		}
	case wire.RuleData:
		b.entry("Rule", d.Entry)
		for _, e := range d.Errata {
			b.entry("Errata", e)
		}
		for _, e := range d.FAQ {
			b.entry("FAQ", e)
		}
		b.rulings(d.Rulings)
		b.list("Effective ", d.Effective)
	case wire.GrepData:
		b.line("Rule matches  %d", len(d.Hits))
		for i, h := range d.Hits {
			b.line("  %d. %s  %s", i+1, h.Ref, h.Title)
		}
	case wire.WhyData:
		b.list("Rules", d.RuleRef)
		for i, s := range d.Chain {
			b.line("  %d. %s  [%s]", i+1, s.Operation, refs(s.RuleRef))
			b.facts("     Before", s.Before)
			b.facts("     After", s.After)
		}
		b.rulings(d.Rulings)
	case wire.StatusData:
		b.line(b.text("VIEW.status"), d.LeaseMs, d.Delegated)
		b.policy(d.Policy)
		for _, c := range d.Channels {
			remaining := b.text("VIEW.unlimited")
			if c.Remaining != nil {
				remaining = strconv.FormatInt(*c.Remaining, 10)
			}
			b.line(b.text("VIEW.channel"), c.ID, c.Kind, c.Window, remaining)
			b.list(b.text("VIEW.members"), c.Members)
		}
	case wire.ActivityData:
		b.line(b.text("VIEW.activity"), d.LeaseMs, d.Ack.CommandID)
	case wire.ConfigureData:
		b.line(b.text("VIEW.ack"), d.Ack.CommandID)
		b.policy(d.Policy)
	case wire.RevokeData:
		b.line(b.text("VIEW.revoke"), d.Delegated, d.Ack.CommandID)
	case wire.SendData:
		b.line(b.text("VIEW.sent"), d.MessageID, d.Ack.CommandID)
	case wire.InboxData:
		for _, m := range d.Messages {
			b.line("  #%d  %s  [%s]  %s", m.MessageID, m.Seat, m.Window, strconv.Quote(m.Text))
		}
		b.line(b.text("VIEW.inbox"), len(d.Messages), d.After)
	}
}

func refs(a wire.Refs) string { return strings.Join(a, ", ") }

func scalar(x wire.Scalar) string {
	switch v := x.(type) {
	case string:
		return strconv.Quote(v)
	case bool, int, int8, int16, int32, int64:
		return fmt.Sprint(v)
	}
	return "?"
}

// Wrap between typed fields or citations only. Keep a single long value
// intact, including spaces, quotes and any escaped control characters.
func (b *page) row(head string, items []string) {
	const indent = "         "
	line := head
	for _, item := range items {
		if utf8.RuneCountInString(line)+2+utf8.RuneCountInString(item) > 92 {
			b.line("%s", line)
			line = indent + item
		} else {
			line += "  " + item
		}
	}
	b.line("%s", line)
}

func (b *page) references(rr wire.Refs) {
	if len(rr) > 0 {
		b.row("Rules    "+rr[0], rr[1:])
	}
}

func (b *page) facts(head string, f wire.Fields) {
	items := make([]string, 0, len(f))
	for _, k := range slices.Sorted(maps.Keys(f)) {
		items = append(items, k+"="+scalar(f[k]))
	}
	b.row(head, items)
}

func (b *page) owner(id *string) string {
	if id == nil {
		return ""
	}
	return fmt.Sprintf(b.text("VIEW.owner"), *id)
}

func (b *page) position(d wire.ViewData) {
	if d.Privacy == "uncertified" {
		b.WriteString(privacyWarning)
	}
	b.view(d.View)
	for i, c := range d.Controls {
		b.line("  %d. Control %s  (%s)", len(d.View.Prompts)+i+1, c.Kind, c.Basis)
	}
}

func (b *page) view(v wire.View) {
	for _, z := range v.Zones {
		b.line(b.text("VIEW.zone"), z.ID, z.Kind, b.owner(z.Owner))
	}
	// Owner and location are independent. A piece owned by someone else
	// can still be in the viewer's private zone. Never infer its audience.
	var order []string
	groups := make(map[string][]wire.Entity)
	for _, e := range v.Entities {
		key := b.owner(e.Owner)
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], e)
	}
	for _, key := range order {
		if key == "" {
			b.line("%s", b.text("VIEW.unowned"))
		} else {
			b.line(b.text("VIEW.entities"), key)
		}
		for _, e := range groups[key] {
			b.entity(e)
		}
	}
	for _, p := range v.Panels {
		b.facts(fmt.Sprintf(b.text("VIEW.panel"), p.ID, p.Widget), p.Props)
	}
	b.tracks(v.Tracks)
	for i, p := range v.Prompts {
		b.line("  %d. Prompt %s@%d for %s  %s  %s", i+1, p.ID, p.Ver, p.Seat, p.Join, strings.Join(p.Tags, ", "))
		b.references(p.RuleRef)
	}
}

func (b *page) entity(e wire.Entity) {
	b.facts(fmt.Sprintf(b.text("VIEW.entity"), e.ID, e.Kind, e.At), e.Facets)
}

func (b *page) tracks(tracks []wire.Track) {
	for _, t := range tracks {
		b.line(b.text("VIEW.track"), t.ID, t.Value, t.Min, t.Max)
	}
}

func describePath(p wire.Path) string {
	parts := make([]string, len(p))
	for i, step := range p {
		value := "[" + strings.Join(step.IDs, ", ") + "]"
		if step.Number != nil {
			value = strconv.FormatInt(*step.Number, 10)
		}
		parts[i] = step.Name + "=" + value
	}
	return strings.Join(parts, " / ")
}

func (b *page) node(n wire.ActionNode) {
	b.slot(n)
	for i, o := range n.Options {
		b.option(i, o, n.Slot.Kind)
	}
}

func (b *page) slot(n wire.ActionNode) {
	s := n.Slot
	count := ""
	if n.Total != nil {
		count = fmt.Sprintf(", total %d", *n.Total)
	}
	b.line("Choose   %s (%s, %s%s)", s.Name, s.Kind, n.Completeness, count)
	b.references(s.RuleRef)
	if s.Min != nil && s.Max != nil {
		b.line("%s", rangeHint(s))
	}
}

func mode(o wire.Option, slot string) string {
	if o.Leaf {
		return "preview"
	}
	if slot == "subset" {
		return "member"
	}
	return "continue"
}

func (b *page) option(i int, o wire.Option, slot string) {
	b.line("  %d. %s  (%s)  %s", i+1, o.Label, o.ID, mode(o, slot))
	b.line("     %s", describePath(o.Path))
}

func rangeHint(s wire.Slot) string {
	if s.Step != nil {
		return fmt.Sprintf("Enter an integer from %d to %d, step %d.", *s.Min, *s.Max, *s.Step)
	}
	hint := fmt.Sprintf("Select %d..%d distinct option numbers, separated by spaces or commas.", *s.Min, *s.Max)
	if *s.Min == 0 {
		hint += " Enter none to select zero."
	}
	return hint
}

func (b *page) event(prefix string, e wire.VisibleEvent) {
	b.facts(fmt.Sprintf("%s%s (%s)", prefix, e.Kind, e.Source), e.Fields)
	b.references(e.RuleRef)
}

func (b *page) stream(events []wire.StreamEvent) {
	for _, e := range events {
		b.event(fmt.Sprintf("  #%d rev %d  ", e.EventID, e.Rev), e.Event)
	}
}

func (b *page) entry(label string, e wire.Entry) {
	b.line("%-9s%s  %s  (%s, %s)", label, e.Ref, e.Title, e.Kind, e.Scheme)
	if len(e.Path) > 0 {
		b.line("Path     %s", strings.Join(e.Path, " / "))
	}
	pages := make([]string, len(e.Pages))
	for i, p := range e.Pages {
		pages[i] = strconv.FormatInt(p, 10)
	}
	b.list("Pages", pages)
	b.line("  %s", e.Text)
	b.list("See also", e.Xrefs)
	b.list("Amends", e.Amends)
	b.list("Flags", e.Flags)
	if e.Hash != "" {
		b.line("Hash     %s", e.Hash)
	}
}

func (b *page) rulings(rs []wire.Ruling) {
	for _, r := range rs {
		b.line("Ruling   %s (%s, %s)  %s", r.ID, r.Status, r.SourceTier, r.Question)
		if r.Decision != nil {
			b.line("Decision %s", *r.Decision)
		}
		for _, c := range r.Citations {
			b.line("Source   %s  %s  %s", c.Ref, c.Edition, c.Locator)
		}
		b.list("Affects", r.Affects)
		b.list("Tests", r.Tests)
	}
}

func (b *page) policy(p wire.Policy) {
	b.line(b.text("VIEW.policy"), p.Level, p.Enabled)
	for _, k := range slices.Sorted(maps.Keys(p.Overrides)) {
		b.line(b.text("VIEW.override"), k, p.Overrides[k])
	}
	for _, o := range p.Orders {
		b.line(b.text("VIEW.order"), o.Kind, o.Source, o.Field, o.Op, scalar(o.Value))
	}
}
