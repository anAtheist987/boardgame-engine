package bgecmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/host"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/seat/launcher"
	"bge.invalid/engine/seat/turn"
	"bge.invalid/engine/unstable/client"
	"bge.invalid/engine/unstable/client/messages"
	"bge.invalid/engine/wire"
)

const (
	recoveryView = "bge view -m m1 -s A"
	recoveryTurn = "bge turn -m m1 -s A"
)

func recoveryNewAt(match string) string {
	return "bge new -m " + match + " -s A --game DEMO --config setup --command-id "
}

func recoveryCLI(t *testing.T, cli string, exit int, want ...string) string {
	t.Helper()
	args := strings.Fields(cli)
	if args[0] != "bge" {
		t.Fatal(cli)
	}
	// The composed CLI enables these languages. No title-specific rendering
	// or test handler supplies the error or its next step.
	opts := Options{Turn: turn.Hooks{Languages: []string{"en", "zh"}}}
	var b strings.Builder
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if got := opts.Run(ctx, args[1:], strings.NewReader(""), &b, demo.Game()); got != exit {
		t.Fatalf("%s: exit %d, want %d: %s", cli, got, exit, b.String())
	}
	for _, w := range want {
		if !strings.Contains(b.String(), w) {
			t.Fatalf("%s: missing %q in %q", cli, w, b.String())
		}
	}
	return b.String()
}

func recoveryPacket(t *testing.T, cli string, exit int) wire.Response {
	t.Helper()
	line := recoveryCLI(t, cli, exit)
	r, err := wire.DecodeResponse([]byte(line))
	if err != nil || r.ExitCode() != exit {
		t.Fatalf("%s: invalid response: %v %s", cli, err, line)
	}
	raw, err := wire.Canonical(r)
	if err != nil || line != string(raw)+"\n" {
		t.Fatalf("%s: expected canonical v1 and one LF", cli)
	}
	return r
}

func recoveryFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

// All calls use a disposable operator and local relays without a harness.
// Only the creator can run new. A normal operator seat cannot reproduce it.
func recoveryTable(t *testing.T, lang, match string, delegate bool) {
	t.Helper()
	freshShell(t)
	t.Setenv("BGE_LANG", lang)
	op, err := host.Open(t.Context(), host.Config{Dir: t.TempDir(), Games: plugin.Compose(demo.Game())})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := op.Close(); err != nil {
			t.Error(err)
		}
	})
	bind := func(role host.Role) {
		r, code := op.Bind(t.Context(), host.Binding{Match: match, Seat: "A", Role: role, Create: role == host.Principal}, time.Minute, nil)
		if code != "" {
			t.Fatal(code)
		}
		t.Cleanup(func() {
			if err := r.Close(); err != nil {
				t.Error(err)
			}
		})
		t.Setenv("BGE_ENDPOINT", r.Endpoint())
	}
	bind(host.Principal)
	if delegate {
		recoveryCreate(t, match)
		recoveryFile(t, "policy", `{"enabled":true,"level":"L0"}`)
		recoveryPacket(t, "bge table -m "+match+" -s A configure --policy policy --command-id recovery_configure", 0)
		bind(host.Delegate)
	}
}

func recoveryCreate(t *testing.T, match string) {
	t.Helper()
	recoveryFile(t, "setup", `{"scenario":"single","seats":["A"],"variants":{}}`)
	r := recoveryPacket(t, recoveryNewAt(match)+"demo_create_0001", 0)
	if r.Replayed || r.Receipt == nil || r.Receipt.Rev != 1 {
		t.Fatal("expected a fresh DEMO creation")
	}
}

func checkCreatorHelp(t *testing.T, screen string) {
	t.Helper()
	_, step, ok := strings.Cut(strings.TrimSpace(screen), "\n  ")
	if !ok || step != "bge new --help" || strings.Contains(screen, "bge start") {
		t.Fatalf("unsafe creator recovery: %q", screen)
	}
	recoveryCLI(t, step, 0, "bge new -m MATCH -s SEAT", "--command-id=ID", "--config FILE")
}

func TestTableRecoveryCreatorBinding(t *testing.T) {
	const match = "trial.2:A-9"
	recoveryTable(t, "en", match, false)
	recoveryFile(t, "setup;other", `{"scenario":"other","seats":["A"],"variants":{"private":"$secret"}}`)
	cli := strings.Replace(recoveryNewAt(match), "setup ", "setup;other ", 1) + "creator_token_0001"
	screen := recoveryCLI(t, cli+" --human", wire.ExitRejected, "single scenario")
	checkCreatorHelp(t, screen)
	if err := os.Unsetenv("BGE_LANG"); err != nil {
		t.Fatal(err)
	}
	guided := recoveryPacket(t, cli+" --json", wire.ExitRejected)
	if guided.Reject == nil || !slices.Equal(guided.Reject.Fix, []string{"bge new --help"}) {
		t.Fatal("wrong guidance without defaults")
	}
	recoveryCLI(t, guided.Reject.Fix[0], 0, "--config FILE")
	for _, input := range []string{"setup;other", "creator_token_0001", "$secret"} {
		if strings.Contains(screen, input) {
			t.Fatal("echoed caller input")
		}
	}
	recoveryCreate(t, match)
}

func TestTableRecoveryProviderFix(t *testing.T) {
	recoveryTable(t, "en", "m1", false)
	recoveryFile(t, "setup", `{"scenario":"other","seats":["A"],"variants":{}}`)
	cli := recoveryNewAt("m1") + "recovery_scenario"
	inv, code := client.Parse(strings.Fields(cli)[1:], nil)
	if code != "" {
		t.Fatal(code)
	}
	r := recoveryPacket(t, cli, wire.ExitRejected)
	if r.Reject == nil || r.Reject.Code != "INVALID_CONFIG" || len(r.Reject.Fix) != 0 {
		t.Fatal("expected unguided DEMO denial")
	}
	// Vary the request alone. The code and title reference are insufficient
	// to select DEMO creator guidance for a different invocation.
	other := inv.Request
	other.Game = "OTHER"
	for _, q := range []wire.Request{other, {V: 1, Cmd: "rule", Game: "DEMO", Ref: "DEMO:rules#1"}} {
		o := client.Output{Command: q.Cmd, Request: q, Lang: "en", JSON: true}
		var out strings.Builder
		if o.Write(&out, r, "") != wire.ExitRejected || strings.Contains(out.String(), "bge new --help") {
			t.Fatal("creator guidance escaped its request")
		}
	}
	for _, fixes := range [][]string{nil, {"bge rule demo 1 --human", "bge new --help --lang en"}} {
		e := *r.Reject
		e.Fix = slices.Clone(fixes)
		response := r
		response.Reject = &e
		before, err := wire.Canonical(response)
		if err != nil {
			t.Fatal(err)
		}
		for _, mode := range []string{"pipe", "json", "human"} {
			o := client.Output{Command: "new", Request: inv.Request, Lang: "en", Plain: true,
				JSON: mode == "json", Human: mode == "human"}
			var out strings.Builder
			if o.Write(&out, response, "") != wire.ExitRejected {
				t.Fatal("wrong exit")
			}
			after, err := wire.Canonical(response)
			if err != nil || string(after) != string(before) {
				t.Fatalf("%s mutated provider response", mode)
			}
			switch {
			case mode == "pipe" || mode == "json" && len(fixes) > 0:
				if out.String() != string(before)+"\n" {
					t.Fatalf("%s changed provider bytes", mode)
				}
			case mode == "human" && len(fixes) > 0:
				if !strings.HasSuffix(out.String(), "\n  "+strings.Join(fixes, "\n  ")+"\n") {
					t.Fatal("provider steps lost or reordered")
				}
			}
		}
	}
}

func TestTableRecoveryDemo(t *testing.T) {
	// Compare the entire recovered position, menu and preview to the
	// published conformance packets, even after a durable commit refusal.
	data, err := os.ReadFile("../contracts/v1/vectors.json")
	var vectors []struct{ Name, Canonical string }
	if err != nil || json.Unmarshal(data, &vectors) != nil {
		t.Fatal("cannot load v1 conformance vectors")
	}
	golden := map[string]string{}
	for _, v := range vectors {
		golden[v.Name] = v.Canonical
	}
	const (
		action = " -m m1 -s A --basis p1@1 --action bad"
		prefix = "bge expand -m m1 -s A --basis p1@1 --path bad"
	)
	for _, tc := range []struct {
		code, slot, cli, input, en, zh string
	}{
		{"INVALID_CONFIG", "scenario", recoveryNewAt("m1") + "recovery_scenario", `{"scenario":"Single","seats":["A"],"variants":{}}`, "single scenario", "single 剧本"},
		{"INVALID_CONFIG", "seats", recoveryNewAt("m1") + "recovery_bad_seats", `{"scenario":"single","seats":["A","B"],"variants":{}}`, "seat A", "A 席位"},
		{"INVALID_CONFIG", "variants", recoveryNewAt("m1") + "recovery_variants", `{"scenario":"single","seats":["A"],"variants":{"extra":false}}`, "no extra variants", "不带额外变体"},
		{"ILLEGAL_PREFIX", "kind", prefix, `[{"name":"kind","ids":["finish"]}]`, "no deeper choice", "没有更深层"},
		{"ILLEGAL_PREFIX", "kind", prefix + " --cursor next", `[{"name":"kind","ids":["other"]}]`, "no deeper choice", "没有更深层"},
		{"ILLEGAL_ACTION", "kind", "bge preview" + action, `{"kind":"other","path":[{"name":"kind","ids":["other"]}]}`, "Only the finish move", "只允许执行结束行动"},
		{"ILLEGAL_ACTION", "kind", "bge commit" + action + " --command-id recovery_bad_move", `{"kind":"finish","path":[{"name":"kind","ids":["finish"]},{"name":"extra","number":1}]}`, "Only the finish move", "只允许执行结束行动"},
	} {
		for _, lang := range []string{"en", "zh"} {
			t.Run(tc.code+"/"+tc.slot+"/"+strings.Fields(tc.cli)[1]+"/"+lang, func(t *testing.T) {
				recoveryTable(t, lang, "m1", false)
				cause, decision, bound := tc.en, "Choose a move", "already tied to a seat"
				if lang == "zh" {
					cause, decision, bound = tc.zh, "选择行动", "已经绑着一个席位"
				}
				fix := recoveryView
				if tc.code == "INVALID_CONFIG" {
					recoveryFile(t, "setup", tc.input)
					fix = "bge new --help"
				} else {
					recoveryCreate(t, "m1")
					recoveryFile(t, "bad", tc.input)
				}
				raw := recoveryPacket(t, tc.cli, wire.ExitRejected)
				e := raw.Reject
				if raw.Replayed || e == nil || e.Code != tc.code || e.Slot == nil || *e.Slot != tc.slot ||
					!slices.Equal(e.RuleRef, wire.Refs{"DEMO:rules#1"}) || e.Message != "That choice is unavailable." {
					t.Fatalf("wrong title refusal: %+v", e)
				}
				if tc.code == "INVALID_CONFIG" {
					if len(e.Fix) != 0 || raw.Rev != 0 {
						t.Fatal("implicit pipe gained guidance or a position")
					}
				} else if !slices.Equal(e.Fix, []string{fix}) || raw.Rev != 1 {
					t.Fatal("lost kernel view fix or changed position")
				}
				raw.Replayed = strings.HasPrefix(tc.cli, "bge commit ")
				guided := recoveryPacket(t, tc.cli+" --json", wire.ExitRejected)
				if tc.code == "INVALID_CONFIG" {
					e.Fix = []string{fix}
				}
				expected, err := wire.Canonical(raw)
				got, err2 := wire.Canonical(guided)
				if err != nil || err2 != nil || string(got) != string(expected) {
					t.Fatalf("JSON changed beyond empty fix or durable replay: %s", got)
				}
				screen := recoveryCLI(t, tc.cli+" --human", wire.ExitRejected, cause, "  "+fix+"\n")
				if strings.Contains(screen, tc.code) || unfilledSlot.MatchString(screen) {
					t.Fatal(screen)
				}
				step := guided.Reject.Fix[0]
				if tc.code == "INVALID_CONFIG" {
					checkCreatorHelp(t, screen)
					recoveryCLI(t, step, 0, "bge new -m MATCH -s SEAT", "--command-id=ID", "--config FILE")
					recoveryCLI(t, "bge start demo", wire.ExitNotYours, bound)
					recoveryCreate(t, "m1")
					step = recoveryView
				}
				recoveryCLI(t, step+" --human", 0, "1. "+decision)
				recoveryFile(t, "finish", `{"kind":"finish","path":[{"name":"kind","ids":["finish"]}]}`)
				for _, cli := range []string{step, "bge expand -m m1 -s A --basis p1@1", "bge preview -m m1 -s A --basis p1@1 --action finish"} {
					cmd := strings.Fields(cli)[1]
					line := recoveryCLI(t, cli, 0)
					if line != golden[cmd+"-reply"]+"\n" {
						t.Fatalf("recovered %s differs from v1: %s", cmd, line)
					}
				}
			})
		}
	}
}

// Shell and private reports have no v1 rejection. Check the catalogue separately.
func recoveryAdvice(t *testing.T, lang, code, en, zh, step string) string {
	t.Helper()
	fields := map[string]string{"match": "m1", "seat": "A", "command": "turn"}
	cause := en
	if lang == "zh" {
		cause = zh
	}
	program := messages.Program(lang, code, fields)
	for _, tr := range []messages.Text{messages.Lookup(lang, code, fields), program} {
		if !strings.Contains(tr.What, cause) || tr.Why == "" || len(tr.Next) != 1 ||
			hasHanRune(tr.Why) != (lang == "zh") || !isUsableStep(tr.Next[0]) || unfilledSlot.MatchString(tr.What+tr.Why+tr.Next[0]) {
			t.Fatalf("%s/%s: missing cause or recovery: %+v", code, lang, tr)
		}
		if code == "STATE_UNREADABLE" {
			stop, host := "Stop", "table host"
			if lang == "zh" {
				stop, host = "停手", "桌主"
			}
			if !strings.Contains(tr.Next[0], stop) || !strings.Contains(tr.Next[0], host) || strings.Contains(tr.Next[0], "bge ") {
				t.Fatal("unreadable notes require operator intervention")
			}
		} else if step != "" && tr.Next[0] != step {
			t.Fatalf("%s: expected %q, got %q", code, step, tr.Next)
		}
	}
	return program.Next[0]
}

func TestTableRecoveryManualOverrides(t *testing.T) {
	const match = "trial.2:A-9"
	const cli = "bge turn -m " + match + " -s A"
	recoveryTable(t, "en", match, true)
	for _, env := range [][2]string{{match, "B"}, {"other", "A"}, {"bad;id", "$seat"}} {
		t.Setenv("BGE_MATCH", env[0])
		t.Setenv("BGE_SEAT", env[1])
		for _, tc := range []struct{ args, flags string }{{"show 2", " --wait 0"}, {"rules R2", " --full"}} {
			out := recoveryCLI(t, cli+" "+tc.args, wire.ExitRejected)
			_, step, ok := strings.Cut(strings.TrimSpace(out), "Run: ")
			if !ok || step != cli+tc.flags {
				t.Fatal(out)
			}
			recoveryCLI(t, step, 0, "1 finish -> ended")
		}
	}
}

func TestTableRecoveryTurn(t *testing.T) {
	const (
		badEN = "NO_OPTION No such option number. Run: bge turn"
		badZH = "当前没有这个可选项。请运行 bge turn 查看可选列表。"
	)
	for _, tc := range []struct{ args, en, zh string }{
		{"show 2", badEN, badZH},
		{"do 2", badEN, badZH},
		{"more", "NO_OPTION No further pages in the current list. Run bge turn to refresh the current list.", "当前列表已到最后一页，没有更多选项。请运行 bge turn 刷新当前列表。"},
		{"rules R2", "NO_RULES Unknown rule alias for this seat. Run: bge turn --full", "当前席位没有这条规则简称。请运行 bge turn --full 查看完整清单。"},
	} {
		for _, lang := range []string{"en", "zh"} {
			t.Run(tc.args+"/"+lang, func(t *testing.T) {
				recoveryTable(t, lang, "m1", true)
				cli := recoveryTurn + " " + tc.args + " --lang " + lang
				want, help := tc.en, "Usage"
				if lang == "zh" {
					want, help = tc.zh, "托管席位"
				}
				recoveryCLI(t, cli+" --human", wire.ExitUsage, help, "--full")
				short, follow, result := "bge turn", "show 1", "1 -> finish"
				var fix string
				if tc.args == "rules R2" {
					short, follow, result = "bge turn --full", "rules R1", "DEMO:rules#1"
					fix = recoveryAdvice(t, lang, "NO_RULES", "short rule label", "没有这条简称", recoveryTurn+" --full")
				} else {
					fix = recoveryAdvice(t, lang, "NO_OPTION", "no move with that option number", "没有对应这个编号", recoveryTurn+" --wait 0")
				}
				if tc.args == "more" {
					recoveryCLI(t, fix, 0, "R1: DEMO:rules#1", "1 finish -> ended")
				}
				// The shell emits text even with --json. Check the complete
				// line and follow the command on the same binding.
				for i, mode := range []struct{ flag, step, base string }{
					{"", fix, recoveryTurn}, {" --json", fix, recoveryTurn}, {"", short, "bge turn"},
				} {
					if mode.step == short {
						recoveryCLI(t, short, wire.ExitUsage, "-m MATCH -s SEAT")
						t.Setenv("BGE_MATCH", "m1")
						t.Setenv("BGE_SEAT", "A")
					}
					out := recoveryCLI(t, cli+mode.flag, wire.ExitRejected)
					if out != strings.Replace(want, short, mode.step, 1)+"\n" {
						t.Fatalf("%s: unexpected recovery %q", cli, out)
					}
					ref := "rules R1\n"
					if tc.args == "rules R2" || i == 0 && tc.args != "more" {
						ref = "R1: DEMO:rules#1"
					}
					recoveryCLI(t, mode.step, 0, ref, "1 finish -> ended")
					recoveryCLI(t, mode.base+" "+follow, 0, result)
				}
			})
		}
	}
}

// Keep the delegate's view and status. Widen only its projected menu to
// exercise the real continuation cursor without submitting any choice.
func TestTableRecoveryPages(t *testing.T) {
	recoveryTable(t, "en", "m1", true)
	h, err := launcher.PilotHandler()
	if err != nil {
		t.Fatal(err)
	}
	c := turn.ShellConfig{Match: "m1", Seat: "A", Dir: t.TempDir()}
	for _, tc := range []struct {
		name, args, want string
		exit             int
	}{
		{"unseen", "more", "NO_OPTION ", wire.ExitRejected},
		{"first", "", "bge turn more", 0},
		{"next", "more", "move41", 0},
		{"last", "more", "NO_OPTION No further pages", wire.ExitRejected},
		{"stale", "more", "NO_OPTION ", wire.ExitRejected},
		{"revoked", "more", "NOT_YOURS", wire.ExitRejected},
	} {
		read := func(ctx context.Context, q wire.Request) wire.Response {
			if q.IsWrite() {
				t.Fatal("pagination attempted a write")
			}
			if tc.name == "revoked" {
				return wire.Failure("NOT_YOURS")
			}
			r := h(ctx, q)
			if tc.name == "stale" {
				r.Rev++
			}
			if q.Cmd == "expand" && r.OK {
				d := r.Data.(wire.ExpandData)
				d.Node.Options = nil
				for i := 1; i <= 41; i++ {
					id := "move" + strconv.Itoa(i)
					path := wire.Path{{Name: "kind", IDs: []string{id}}}
					d.Node.Options = append(d.Node.Options, wire.Option{ID: id, Path: path, Leaf: true})
				}
				*d.Node.Total = int64(len(d.Node.Options))
				r.Data = d
			}
			return r
		}
		var out strings.Builder
		exit := turn.Shell(t.Context(), read, c, strings.Fields(tc.args), &out)
		if exit != tc.exit || !strings.Contains(out.String(), tc.want) ||
			strings.Contains(out.String(), "No further pages") != (tc.name == "last") {
			t.Fatalf("%s: exit %d, got %q", tc.name, exit, out.String())
		}
	}
}

func TestTableRecoveryNotes(t *testing.T) {
	for _, lang := range []string{"en", "zh"} {
		t.Run(lang, func(t *testing.T) {
			recoveryTable(t, lang, "m1", true)
			recoveryAdvice(t, lang, "STATE_UNREADABLE", "notes file", "本地笔记文件", "")
			read, save, stop := ".bge-turn cannot be used", "could not be saved", "Ask the operator"
			if lang == "zh" {
				read, save, stop = "本地记录无法读写", "本地记录无法读写", "联系桌主"
			}
			for _, broken := range []string{"{", `{"match":"other","seat":"A","pending":{}}`} {
				recoveryFile(t, turn.MemoryName, broken)
				cli := recoveryTurn + " do 1 --lang " + lang
				recoveryCLI(t, cli+" --human", wire.ExitUsage, "--full")
				for _, flag := range []string{"", " --json"} {
					recoveryCLI(t, cli+flag, wire.ExitInternal, read, stop)
					if data, err := os.ReadFile(turn.MemoryName); err != nil || string(data) != broken {
						t.Fatal("unreadable state overwritten")
					}
				}
			}

			// Lose only a disposable notes directory between preview and
			// staging. This works without permissions tricks or a real write.
			h, err := launcher.PilotHandler()
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(t.TempDir(), "notes")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			c := turn.ShellConfig{Match: "m1", Seat: "A", Dir: dir, Lang: lang}
			var b strings.Builder
			if turn.Shell(t.Context(), h, c, nil, &b) != 0 || !strings.Contains(b.String(), "1 finish") {
				t.Fatal("no initial menu")
			}
			guard := func(ctx context.Context, q wire.Request) wire.Response {
				if q.IsWrite() {
					t.Fatal("sent a write without durable notes")
				}
				if q.Cmd == "preview" {
					if err := os.Rename(dir, dir+".held"); err != nil {
						t.Fatal(err)
					}
				}
				return h(ctx, q)
			}
			for _, args := range [][]string{{"do", "1"}, {"board"}} {
				b.Reset()
				if exit := turn.Shell(t.Context(), guard, c, args, &b); exit != wire.ExitRejected ||
					!strings.Contains(b.String(), save) || !strings.Contains(b.String(), stop) {
					t.Fatalf("%v: exit %d, %s", args, exit, b.String())
				}
			}
			if r := recoveryPacket(t, recoveryView, 0); r.Rev != 1 {
				t.Fatal("position changed")
			}
		})
	}
}

func TestTableRecoverySession(t *testing.T) {
	for _, lang := range []string{"en", "zh"} {
		t.Run(lang, func(t *testing.T) {
			recoveryTable(t, lang, "m1", true)
			h, err := launcher.PilotHandler()
			if err != nil {
				t.Fatal(err)
			}
			open := func(limit int) *turn.Session {
				s, err := turn.New(t.Context(), h, turn.Config{Match: "m1", Seat: "A", OptionBytes: limit})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(s.Close)
				return s
			}
			check := func(s *turn.Session, cmd, result string, want ...string) {
				t.Helper()
				data := s.Command(cmd)
				var r struct {
					Result, Seat string
					Bytes        int
					Fix, Reject  json.RawMessage
				}
				if json.Unmarshal(data, &r) != nil || r.Seat != "A" || len(data) != r.Bytes ||
					data[len(data)-1] != '\n' || r.Result != result || r.Fix != nil || r.Reject != nil {
					t.Fatalf("%s: expected private result %s, got %s", cmd, result, data)
				}
				for _, w := range want {
					if !strings.Contains(string(data), w) {
						t.Fatalf("%s: missing %q in %s", cmd, w, data)
					}
				}
			}

			s := open(0)
			check(s, "next", "prompt", `"n":1`, `"path":"finish"`)
			check(s, "do 1", "SHOW_REQUIRED")
			recoveryAdvice(t, lang, "SHOW_REQUIRED", "Preview the move", "必须先预演", "")
			step := recoveryTurn + " show 1"
			// Shell memory is independent. A CLI preview cannot authorize
			// the private loop, even if its option number happens to match.
			recoveryCLI(t, step, wire.ExitRejected, "NO_OPTION")
			recoveryCLI(t, recoveryTurn+" --wait 0", 0, "1 finish")
			recoveryCLI(t, step, 0, "1 -> finish")
			check(s, "do 1", "SHOW_REQUIRED")
			check(s, "show 1", "preview", `"kind":"ended"`)
			check(s, "next", "prompt", `"n":2`)
			check(s, "show 1", "SHOW_REQUIRED")
			check(s, "do 1", "SHOW_REQUIRED")
			check(s, "show 2", "preview", `"kind":"ended"`)

			small := open(3)
			check(small, "next", "OPTION_TOO_LARGE")
			recoveryAdvice(t, lang, "OPTION_TOO_LARGE", "too large", "分支太多", "")
			step = recoveryTurn + " --wait 0"
			recoveryCLI(t, step, 0, "1 finish")
			check(small, "next", "OPTION_TOO_LARGE")
			check(open(0), "next", "prompt", `"path":"finish"`)
			if r := recoveryPacket(t, recoveryView, 0); r.Rev != 1 {
				t.Fatal("recovery unexpectedly wrote a move")
			}
		})
	}
}
