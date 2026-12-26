package turn

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"bge.invalid/engine/seat"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/wire"
)

// MemoryName is the seat's private client state. It holds only text this
// seat was already shown, its numbered options and one unresolved packet.
const MemoryName = ".bge-turn"

const enLastPage = "No further pages in the current list. Run bge turn to refresh the current list."

const (
	inline      = 6  // preview every option of a menu this small
	changeLines = 40 // board changes printed before pointing at "board"
	page        = 60000
)

// ShellConfig is one invocation. Wait may exceed one server wait: a seat
// should block here, not spend a model call to ask again.
type ShellConfig struct {
	Match, Seat, Dir string
	Wait             time.Duration
	Full             bool // reprint everything, for a fresh context
	// Situation summarises one seat's view for that seat, or returns nil.
	Situation func(wire.View, string) []string
	Hooks     Hooks
	Lang      string
}

type memory struct {
	Chinese  bool              `json:"chinese,omitempty"`
	Intro    bool              `json:"intro,omitempty"`
	Custom   bool              `json:"custom,omitempty"`
	Match    string            `json:"match"`
	Seat     string            `json:"seat"`
	Rev      int64             `json:"rev"`
	Event    int64             `json:"event"`
	Board    map[string]string `json:"board"`
	Rules    []string          `json:"rules"`
	Policy   string            `json:"policy"`
	Inbox    map[string]int64  `json:"inbox"`
	Options  []offered         `json:"options"`
	Rest     []node            `json:"rest"`
	At       []node            `json:"at"`
	Notes    []string          `json:"notes"`
	Reminded bool              `json:"reminded,omitempty"`
	Phase    string            `json:"phase"`
	Pending  *unresolved       `json:"pending,omitempty"`

	Explained map[string]bool `json:"explained,omitempty"`
}

// offered is an option this seat saw. Seen is the digest of the preview it
// was shown, empty until then.
type offered struct {
	Prompt wire.Prompt `json:"prompt"`
	Action wire.Action `json:"action"`
	Label  string      `json:"label,omitempty"`
	Seen   string      `json:"seen,omitempty"`
	Branch *node       `json:"branch,omitempty"`
}

type unresolved struct {
	Rev    int64           `json:"rev"`
	Packet json.RawMessage `json:"packet"`
}

type shell struct {
	sightView  wire.View
	sightPaths []wire.Path
	listed     bool
	lastPage   bool

	*Session
	cfg ShellConfig
	mem memory
	out strings.Builder
	zh  *Chinese
}

// Shell runs one command and prints one compact text reply:
//
//	turn            wait for a decision, show what changed and the menu
//	turn do N       write option N, then wait and show the next decision
//	turn show N     preview option N
//	turn more       list further options
//	turn find W...  list options with all these words
//	turn report     print the situation and this seat's notes
//	turn note T...  keep a private note; "note drop N" removes one
//	turn board [W]  print the visible board, or rows containing W
//	turn rules R2   recall a rule list printed for this seat
//
// It chooses nothing. An option is written only after this seat has seen its
// preview, or when the preview has no stop and nothing irreversible.
func Shell(ctx context.Context, bound transport.Handler, c ShellConfig, args []string, w io.Writer) int {
	s, err := New(ctx, bound, Config{Match: c.Match, Seat: c.Seat})
	if err != nil || c.Wait < 0 {
		io.WriteString(w, c.text("USAGE", zhAdvice("USAGE"))+"\n")
		return wire.ExitUsage
	}
	defer s.Close()
	sh := &shell{Session: s, cfg: c}
	if !sh.load() {
		io.WriteString(w, c.text("STATE_UNREADABLE "+MemoryName+" cannot be used. Ask the operator before writing again.", zhAdvice("STATE_UNREADABLE"))+"\n")
		return wire.ExitInternal
	}
	code := sh.command(args)
	if code == "" {
		sh.explain()
	}
	if code == "INTERNAL" {
		// A retired relay closes in the middle of a call and lingers on a busy
		// machine. Ask until it answers clearly, so that a takeover is
		// reported as one and not as a passing fault.
		for range 20 {
			_, again := sh.read(sh.request("view"), 0)
			if again == "NOT_YOURS" || again == "LEASE_HELD" {
				code = again
			}
			if again != "INTERNAL" {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	if code == "NOT_YOURS" || code == "LEASE_HELD" {
		// A retired binding keeps its own notes and any uncertain write.
		sh.mem = memory{Match: c.Match, Seat: c.Seat, Notes: sh.mem.Notes, Reminded: sh.mem.Reminded, Pending: sh.mem.Pending}
	}
	if code != "USAGE" && !sh.save() {
		code = "STATE_UNREADABLE"
	}
	exit := wire.ExitOK
	if code != "" {
		line := c.text(code+" "+advice(code), zhAdvice(code))
		if code == "NO_OPTION" && sh.lastPage {
			line = c.text(code+" "+enLastPage, zhLastPage)
		}
		// The note limit adds its own usage hint before the general one.
		if code == "USAGE" && len(args) > 0 && args[0] == "note" {
			line = sh.out.String() + line
			sh.out.Reset()
		}
		// New validated both IDs. Bind only recovery advice, never
		// earlier output that might contain player or provider text.
		if os.Getenv("BGE_MATCH") != c.Match || os.Getenv("BGE_SEAT") != c.Seat {
			cmd := "bge turn -m " + c.Match + " -s " + c.Seat
			if code != "NO_RULES" && code != "USAGE" {
				cmd += " --wait 0"
			}
			line = strings.ReplaceAll(line, "bge turn", cmd)
		}
		sh.line("%s", line)
		exit = wire.ExitRejected
	}
	if _, err := io.WriteString(w, sh.out.String()); err != nil {
		return wire.ExitInternal
	}
	return exit
}

func advice(code string) string {
	switch code {
	case "USAGE":
		return "bge turn | turn do N | turn show N | turn more | turn find WORD... | turn board [WORD] | turn rules R2 | turn report | turn note TEXT"
	case "NO_RULES":
		return "Unknown rule alias for this seat. Run: bge turn --full"
	case "NOT_YOURS", "LEASE_HELD":
		return "This seat is not yours to play now. Stop and ask the operator."
	case "OUTCOME_UNKNOWN":
		return "The last write may have happened. Run: bge turn"
	case "STALE_BASIS":
		return "The position moved. Nothing was written. Run: bge turn"
	case "CONFIRM_REQUIRED":
		return "This choice is reserved for the principal. Nothing was written."
	case "NO_OPTION":
		return "No such option number. Run: bge turn"
	case "STATE_UNREADABLE":
		return "Private state could not be saved. Ask the operator."
	}
	return "Nothing was written. Run: bge turn"
}

func (s *shell) line(format string, args ...any) {
	fmt.Fprintf(&s.out, format+"\n", args...)
}

func (s *shell) path() string { return filepath.Join(s.cfg.Dir, MemoryName) }

func (s *shell) load() bool {
	s.mem = memory{Match: s.cfg.Match, Seat: s.cfg.Seat}
	raw, err := os.ReadFile(s.path())
	if err == nil {
		var m memory
		if json.Unmarshal(raw, &m) != nil {
			return false
		}
		if m.Match == s.cfg.Match && m.Seat == s.cfg.Seat {
			s.mem = m
		} else if m.Pending != nil {
			return false
		}
	} else if !os.IsNotExist(err) {
		return false
	}
	s.localize(wire.View{}, s.mem.Custom)
	if s.mem.Board == nil || s.cfg.Full || s.mem.Chinese != (s.zh != nil) {
		s.mem.Board, s.mem.Policy, s.mem.Phase = map[string]string{}, "", ""
		s.mem.Intro = false
	}
	if s.mem.Inbox == nil || s.cfg.Full {
		s.mem.Inbox = map[string]int64{}
	}
	if s.cfg.Full && s.cfg.Hooks.FirstSight != nil {
		s.mem.Explained = nil
	}
	s.floor = s.mem.Rev
	return true
}

// Replace atomically: a killed process must never leave half a packet.
func (s *shell) save() bool {
	raw, err := json.Marshal(s.mem)
	if err != nil {
		return false
	}
	f, err := os.CreateTemp(s.cfg.Dir, MemoryName+"-*")
	if err != nil {
		return false
	}
	_, werr := f.Write(raw)
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil || serr != nil || cerr != nil || replace(f.Name(), s.path()) != nil {
		os.Remove(f.Name())
		return false
	}
	return true
}

// replace waits out a scanner that holds the old file for a moment, which
// makes Windows refuse the rename.
func replace(from, to string) (err error) {
	for range 200 {
		if err = os.Rename(from, to); err == nil || os.IsNotExist(err) {
			return err
		}
		time.Sleep(25 * time.Millisecond)
	}
	return err
}

func (s *shell) command(args []string) string {
	verb, n := "", 0
	if len(args) > 0 {
		verb = args[0]
	}
	switch {
	case len(args) == 0 || verb == "more" && len(args) == 1 || verb == "board" && len(args) <= 2 || verb == "find" && len(args) > 1 ||
		verb == "report" && len(args) == 1 || verb == "note":
	case (verb == "do" || verb == "show") && len(args) == 2:
		n, _ = strconv.Atoi(args[1])
		if n < 1 || strconv.Itoa(n) != args[1] {
			return "USAGE"
		}
	case verb == "rules" && len(args) == 2:
		n, _ = strconv.Atoi(strings.TrimPrefix(args[1], "R"))
		if n < 1 || "R"+strconv.Itoa(n) != args[1] {
			return "USAGE"
		}
	default:
		return "USAGE"
	}
	if s.mem.Pending != nil {
		// Resolve the old write before anything else, whatever was asked.
		if code := s.settle(true); code != "" {
			return code
		}
		return s.turn()
	}
	if s.mem.Chinese != (s.zh != nil) && (verb == "show" || verb == "do" || verb == "find" || verb == "more") {
		if code := s.translateMenu(); code != "" {
			return code
		}
	}
	switch verb {
	case "rules":
		if _, code := s.status(0); code != "" {
			return code
		}
		if n > len(s.mem.Rules) {
			return "NO_RULES"
		}
		s.line(s.cfg.text("rules R%d: %s", "规则 R%d：%s"), n, s.mem.Rules[n-1])
		return ""
	case "do", "show":
		if n > len(s.mem.Options) {
			// A retired seat must hear that first, not a hint to try again.
			if _, code := s.read(s.request("view"), 0); code != "" {
				return code
			}
			return "NO_OPTION"
		}
		if s.zh != nil && s.mem.Options[n-1].Branch != nil {
			r, code := s.read(s.request("view"), 0)
			if code != "" {
				return code
			}
			s.localize(r.Data.(wire.ViewData).View, s.mem.Custom)
		}
		if verb == "show" {
			return s.look(n)
		}
		return s.act(n)
	case "find":
		return s.find(args[1:])
	case "note":
		return s.note(args[1:])
	case "report":
		r, code := s.read(s.request("view"), 0)
		if code != "" {
			return code
		}
		s.sightView = r.Data.(wire.ViewData).View
		if s.cfg.Hooks.FirstSight != nil {
			s.mem.Explained = nil
		}
		s.brief(s.sightView, "", true)
		return ""
	case "more":
		r, code := s.read(s.request("view"), 0)
		if code != "" {
			return code
		}
		if len(s.mem.Rest) == 0 {
			// An unseen or outdated menu cannot establish a last page.
			s.lastPage = len(s.mem.At) > 0 && s.mem.Rev == r.Rev
			return "NO_OPTION"
		}
		s.localize(r.Data.(wire.ViewData).View, s.mem.Custom)
		return s.menu(s.mem.Rest, r.Rev)
	case "board":
		r, code := s.read(s.request("view"), 0)
		if code != "" {
			return code
		}
		s.sightView = r.Data.(wire.ViewData).View
		word := ""
		if len(args) == 2 {
			word = strings.ToLower(args[1])
		}
		v := r.Data.(wire.ViewData).View
		s.localize(v, s.cfg.Hooks.Match == nil || s.cfg.Hooks.Match(v))
		if s.zh != nil {
			for _, line := range s.zh.Rows(v) {
				if strings.Contains(strings.ToLower(line), word) {
					s.line("%s", line)
				}
			}
			return ""
		}
		for _, row := range board(v) {
			if strings.Contains(strings.ToLower(row.id+" "+row.text), word) {
				s.line("%s", row.text)
			}
		}
		return ""
	}
	return s.turn()
}

// turn blocks across as many server waits as the budget allows.
func (s *shell) turn() string {
	deadline := time.Now().Add(s.cfg.Wait)
	for {
		r, code := s.read(s.request("view"), 0)
		if code != "" {
			return code
		}
		d := r.Data.(wire.ViewData)
		for _, p := range d.View.Prompts {
			if p.Seat != s.cfg.Seat {
				return "NOT_YOURS"
			}
		}
		left := time.Until(deadline).Milliseconds()
		if len(d.View.Prompts) > 0 || slices.Equal(r.Now.Where, []string{"terminal"}) || left <= 0 {
			code = s.report(r)
			if code == "STALE_BASIS" {
				s.out.Reset()
				continue // an unrelated write landed between reads
			}
			return code
		}
		q := s.request("wait")
		q.After, q.Timeout = &r.Rev, min(left, page)
		if _, code = s.read(q, 0); code != "" {
			return code
		}
	}
}

func (s *shell) report(r wire.Response) string {
	d := r.Data.(wire.ViewData)
	s.sightView = d.View
	next := s.mem // commit display state only if the whole reply is built
	next.Custom = s.cfg.Hooks.Match != nil && s.cfg.Hooks.Match(d.View)
	s.localize(d.View, next.Custom)
	next.Chinese = s.zh != nil
	hooks := s.cfg.Hooks.selected(next.Custom)
	if s.zh != nil {
		hooks.Board = s.zh.Board
		hooks.Event = s.zh.Event
	}
	next.Board = map[string]string{}
	head := fmt.Sprintf("%s | %s | rev %d", s.cfg.Seat, strings.Join(r.Now.Where, "/"), r.Rev)
	if s.zh != nil {
		head = fmt.Sprintf("%s | %s | 节点 %d", s.cfg.Seat, s.zh.Phase(r.Now.Where), r.Rev)
	}
	if d.Privacy != "certified" && s.mem.Rev == 0 || s.cfg.Full && d.Privacy != "certified" {
		head += s.cfg.text(" | uncertified build: isolated tests and agreed demos only", " | 未经认证版本，仅限隔离测试与约定演示")
	}
	s.line("%s", head)

	q := s.request("table")
	q.Op = "status"
	st, code := s.read(q, r.Rev)
	if code != "" {
		return code
	}
	status := st.Data.(wire.StatusData)
	if !status.Delegated || !status.Policy.Enabled {
		return "NOT_YOURS"
	}
	if status.LeaseMs != 0 {
		return "LEASE_HELD"
	}
	policy, _ := json.Marshal(status.Policy)
	if next.Policy = string(policy); next.Policy != s.mem.Policy {
		if s.zh != nil {
			s.line("授权：%s", zhPolicy(status.Policy))
		} else {
			s.line("policy: %s", policy)
		}
	}

	after := s.mem.Event
	fresh := s.mem.Rev == 0 && after == 0
	// The seat's projected log is the only visibility boundary on wire v1.
	// Retain a bounded tail across pages, even when the last page is empty.
	var recent []wire.StreamEvent
	printEvent := func(e wire.StreamEvent) {
		if line := hooks.describe(e.Event); line != "" {
			s.line(s.cfg.text("event %d: %s", "事件 %d：%s"), e.EventID, short(line))
		}
	}
	for {
		q := s.request("log")
		q.After, q.Limit = &after, 200
		l, code := s.read(q, r.Rev)
		if code != "" {
			return code
		}
		events := l.Data.(wire.LogData).Events
		for _, e := range events {
			after = e.EventID
			if !informative(e.Event) {
				continue
			}
			if !fresh {
				printEvent(e)
				continue
			}
			if len(recent) == 5 {
				recent = recent[1:]
			}
			recent = append(recent, e)
		}
		if len(events) < 200 {
			break
		}
	}
	for _, e := range recent {
		printEvent(e)
	}
	next.Event = after

	next.Inbox = map[string]int64{}
	for _, c := range status.Channels {
		at := s.mem.Inbox[c.ID]
		for {
			q := s.request("table")
			q.Op, q.Channel, q.After = "inbox", c.ID, &at
			m, code := s.read(q, 0)
			if code != "" {
				return code
			}
			box := m.Data.(wire.InboxData)
			for _, x := range box.Messages {
				if x.Seat != s.cfg.Seat {
					s.line(s.cfg.text("message in %s from %s: %q", "频道 %s 收到 %s 的消息：%q"), c.ID, x.Seat, x.Text)
				}
			}
			if at = box.After; len(box.Messages) < 50 {
				break
			}
		}
		next.Inbox[c.ID] = at
	}

	printed, hidden := 0, 0
	show := func(line string) {
		if printed++; printed <= changeLines || len(s.mem.Board) == 0 {
			s.line("%s", line)
		} else {
			hidden++
		}
	}
	if hooks.Board != nil {
		hooks.Board(d.View, s.mem.Board, next.Board, show)
	} else {
		for _, row := range board(d.View) {
			next.Board[row.id] = row.text
			if old, known := s.mem.Board[row.id]; !known || old != row.text {
				show(row.text)
			}
		}
	}
	gone := []string{}
	for id := range s.mem.Board {
		if _, still := next.Board[id]; !still {
			gone = append(gone, s.mem.Board[id])
		}
	}
	slices.Sort(gone)
	for _, text := range gone {
		show(s.cfg.text("gone: ", "已移除：") + text)
	}
	if hidden > 0 {
		s.line(s.cfg.text("%d more changes: bge turn board", "另有 %d 处变化，运行 bge turn board 查看"), hidden)
	}

	next.Rev, next.Options, next.Rest, next.At = r.Rev, nil, nil, nil
	previous := s.mem
	s.mem = next
	if len(d.View.Prompts) > 0 {
		s.brief(d.View, strings.Join(r.Now.Where, "/"), false)
	}
	switch {
	case slices.Equal(r.Now.Where, []string{"terminal"}):
		s.line(s.cfg.text("The game is over.", "本局已结束。"))
	case len(d.View.Prompts) == 0:
		s.line(s.cfg.text("No decision for you yet. Run: bge turn", "目前还没轮到我方。运行 bge turn 等待。"))
	default:
		var at []node
		for _, p := range d.View.Prompts {
			at = append(at, node{Prompt: p, Path: wire.Path{}})
		}
		if code := s.menu(at, r.Rev); code != "" {
			// A stale expansion discards this reply. Retry from the same
			// event watermark and board the seat actually saw.
			s.mem = previous
			return code
		}
	}
	return ""
}

// run finds how far options form one numeric range, so a bid menu is a line.
func run[T any](all []T, i int, get func(T) entry) int {
	j := i
	for j+1 < len(all) {
		a, b := get(all[j]), get(all[j+1])
		x, y := a.action.Path[len(a.action.Path)-1], b.action.Path[len(b.action.Path)-1]
		if x.Number == nil || y.Number == nil || x.Name != y.Name || *y.Number != *x.Number+1 || a.label != b.label ||
			basis(a.prompt) != basis(b.prompt) || !slices.EqualFunc(a.action.Path[:len(a.action.Path)-1], b.action.Path[:len(b.action.Path)-1], sameStep) {
			break
		}
		j++
	}
	return j
}

func sameStep(a, b wire.Step) bool {
	return a.Name == b.Name && slices.Equal(a.IDs, b.IDs) &&
		(a.Number == nil) == (b.Number == nil) && (a.Number == nil || *a.Number == *b.Number)
}

func span(n, from int, leaves []entry) string { return (&shell{}).span(n, from, leaves) }
func (s *shell) span(n, from int, leaves []entry) string {
	prefix := leaves[0]
	if len(leaves) == 1 {
		return strconv.Itoa(n) + " " + s.text(prefix, from)
	}
	last := len(leaves) - 1
	slot := len(prefix.action.Path) - 1
	name := prefix.action.Path[slot].Name
	if s.zh != nil {
		name = s.zh.Slot(name, prefix.action.Path)
	}
	prefix.action.Path = prefix.action.Path[:slot]
	pair := func(i int) string {
		return fmt.Sprintf("%d=%d", n+i, *leaves[i].action.Path[slot].Number)
	}
	sep := ", "
	if last == 2 {
		sep += pair(1) + ", "
	} else if last > 2 {
		sep = " ... "
	}
	title := strings.TrimSpace(s.text(prefix, from) + " " + name)
	return fmt.Sprintf("%d-%d %s: %s%s%s", n, n+last, title, pair(0), sep, pair(last))
}

func (s *shell) preview(o offered, rev int64) (wire.PreviewData, string, string) {
	q := s.request("preview")
	q.Basis, q.Action = basis(o.Prompt), &o.Action
	r, code := s.read(q, rev)
	if code != "" {
		return wire.PreviewData{}, "", code
	}
	d := r.Data.(wire.PreviewData)
	digest, err := wire.Digest(d)
	if err != nil {
		return wire.PreviewData{}, "", "INTERNAL"
	}
	return d, digest, ""
}

func (s *shell) confirm(n int, d wire.PreviewData, digest string) {
	o := &s.mem.Options[n-1]
	o.Seen = digest
	s.sightPaths = []wire.Path{o.Action.Path}
	e := entry{o.Prompt, o.Action, o.Label}
	s.line(s.cfg.text("%d -> %s: %s", "%d -> %s | %s"), n, s.text(e, 0), s.hooks().effect(d))
}

func (s *shell) look(n int) string {
	o := &s.mem.Options[n-1]
	if o.Branch != nil {
		return s.menu([]node{*o.Branch}, 0)
	}
	d, digest, code := s.preview(*o, 0)
	if code != "" {
		return code
	}
	s.confirm(n, d, digest)
	s.line(s.cfg.text("Run: bge turn do %d", "确认执行请运行 bge turn do %d"), n)
	return ""
}

// act writes exactly option n. The preview runs again at the live position
// and must equal what this seat was shown.
func (s *shell) act(n int) string {
	o := s.mem.Options[n-1]
	if o.Branch != nil {
		s.line(s.cfg.text("%d is not a complete action.", "第 %d 项还需继续选择。"), n)
		return s.menu([]node{*o.Branch}, 0)
	}
	live, code := s.read(s.request("view"), 0)
	if code != "" {
		return code
	}
	if !slices.ContainsFunc(live.Data.(wire.ViewData).View.Prompts, func(p wire.Prompt) bool {
		return p.Seat == s.cfg.Seat && basis(p) == basis(o.Prompt)
	}) {
		return "STALE_BASIS"
	}
	policy, code := s.status(live.Rev)
	if code != "" {
		return code
	}
	if !allowed(policy, live.Now.Where, o.Prompt) {
		return "CONFIRM_REQUIRED"
	}
	d, digest, code := s.preview(o, live.Rev)
	if code != "" {
		return code
	}
	if o.Seen != digest && (o.Seen != "" || d.Stop != nil || d.Irreversible) {
		if o.Seen != "" {
			s.line(s.cfg.text("The effect of %d changed since you saw it.", "第 %d 项的预演结果有变化，请重新核对。"), n)
		}
		s.confirm(n, d, digest)
		s.line(s.cfg.text("Not written. To accept this, run again: bge turn do %d", "刚才未写入。确认无误后，请再次运行 bge turn do %d"), n)
		return ""
	}
	q := s.request("commit")
	q.Basis, q.Action, q.CommandID = basis(o.Prompt), &o.Action, rand.Text()
	if strings.HasPrefix(o.Action.Kind, "draft.") {
		q.Cmd = "draft"
	}
	packet, err := wire.Canonical(q)
	if err != nil {
		return "INTERNAL"
	}
	if _, err = wire.DecodeRequest(packet); err != nil {
		return "PROVIDER_FAULT"
	}
	// The packet is on disk before it can reach the host.
	s.mem.Pending = &unresolved{live.Rev, packet}
	s.mem.Options, s.mem.Rest, s.mem.At = nil, nil, nil
	if !s.save() {
		s.mem.Pending = nil
		return "STATE_UNREADABLE"
	}
	if code = s.settle(false); code != "" {
		return code
	}
	return s.turn()
}

// settle sends the one retained packet. Only a matching receipt, or a first
// definite rejection, clears it. It never mints a second command ID.
func (s *shell) settle(recovering bool) string {
	p := s.mem.Pending
	q, err := wire.DecodeRequest(p.Packet)
	if err != nil {
		return "OUTCOME_UNKNOWN"
	}
	for attempt := 0; attempt < 2; attempt++ {
		if s.ctx.Err() != nil {
			return "OUTCOME_UNKNOWN"
		}
		r := s.call(s.ctx, q)
		if !seat.Matches(q, r) || r.OK && r.Rev <= p.Rev {
			continue
		}
		if r.OK {
			s.mem.Pending = nil
			s.floor = max(s.floor, r.Rev)
			word := "done"
			if r.Replayed {
				word = "already done"
			}
			if s.zh != nil {
				word = "已执行"
				if r.Replayed {
					word = "此前已执行"
				}
				s.line("%s：%s | 回执 %s 节点 %d", word, s.zh.Kind(q.Action.Kind), r.Receipt.CommandID, r.Receipt.Rev)
			} else {
				s.line("%s: %s | receipt %s rev %d", word, q.Action.Kind, r.Receipt.CommandID, r.Receipt.Rev)
			}
			return ""
		}
		code := r.Reject.Code
		if code == "OUTCOME_UNKNOWN" {
			continue
		}
		if !recovering && attempt == 0 {
			s.mem.Pending = nil
			return code
		}
		if code == "NOT_YOURS" || code == "LEASE_HELD" {
			return code
		}
		return "OUTCOME_UNKNOWN"
	}
	return "OUTCOME_UNKNOWN"
}

type row struct{ id, text string }

// board renders each visible thing as one stable line, so a diff by line is
// a diff of facts.
func board(v wire.View) []row {
	var rows []row
	for _, z := range v.Zones {
		// The private container adds no fact to its contents.
		if z.ID == "private" && z.Owner != nil {
			continue
		}
		text := z.Kind + " " + z.ID
		if z.Owner != nil {
			text += " of " + *z.Owner
		}
		rows = append(rows, row{"z/" + z.ID, short(text)})
	}
	for _, e := range v.Entities {
		text := e.Kind + " " + e.ID
		if e.At != "" {
			text += " at " + e.At
		}
		if e.Owner != nil {
			text += " of " + *e.Owner
		}
		if f := FormatFields(e.Facets); f != "" {
			text += ": " + f
		}
		rows = append(rows, row{"e/" + e.ID, short(text)})
	}
	for _, t := range v.Tracks {
		text := t.ID + " = " + strconv.FormatInt(t.Value, 10)
		if t.Max < wire.MaxInt {
			text += " of " + strconv.FormatInt(t.Max, 10)
		}
		rows = append(rows, row{"t/" + t.ID, text})
	}
	for _, p := range v.Panels {
		rows = append(rows, row{"p/" + p.ID, p.ID + ": " + FormatFields(p.Props)})
	}
	return rows
}

// FormatFields writes nonempty fields in stable name order.
func FormatFields(f wire.Fields) string {
	names := make([]string, 0, len(f))
	for name := range f {
		names = append(names, name)
	}
	slices.Sort(names)
	kept := names[:0]
	for _, name := range names {
		text, ok := f[name].(string)
		if !ok {
			raw, _ := json.Marshal(f[name])
			text = string(raw)
		}
		if text != "" {
			kept = append(kept, name+"="+text)
		}
	}
	return strings.Join(kept, " ")
}

func informative(e wire.VisibleEvent) bool {
	return len(e.Fields) > 0 || e.Kind != "changed" && e.Kind != "ack"
}

func (h Hooks) describe(e wire.VisibleEvent) string {
	if h.Event != nil {
		return h.Event(e)
	}
	text := e.Kind
	if f := FormatFields(e.Fields); f != "" {
		text += " " + f
	}
	return text
}

func (h Hooks) effect(d wire.PreviewData) string {
	parts := []string{}
	for _, e := range d.Events {
		if line := h.describe(e); line != "" {
			parts = append(parts, line)
		}
	}
	if h.zh != nil {
		if d.Stop != nil {
			parts = append(parts, "后续取决于"+map[string]string{"random": "随机结果", "hidden": "隐藏信息", "other-seat": "其他玩家的选择"}[d.Stop.Reason])
		}
		if len(parts) == 0 {
			parts = append(parts, "暂无可见变化")
		}
		if d.Irreversible {
			parts = append(parts, "无法撤销")
		}
		return strings.Join(parts, "；")
	}
	if d.Stop != nil {
		parts = append(parts, "then unknown ("+d.Stop.Reason+")")
	}
	if len(parts) == 0 {
		parts = append(parts, "no visible effect")
	}
	if d.Irreversible {
		parts = append(parts, "cannot be undone")
	}
	return strings.Join(parts, "; ")
}
