package client

import (
	"bytes"
	"strings"
	"testing"

	"bge.invalid/engine/unstable/client/messages"
	"bge.invalid/engine/wire"
)

var seatCopyWant = map[string]map[string]string{
	"list": {
		"en": "The next command lists up to ten entries in this table's rulebook.",
		"zh": "下面的命令会列出本桌规则书里最多十个条目。",
	},
	"finish": {
		"en": "The next command searches this table's rulebook for the English word Finish.",
		"zh": "下面的命令会在本桌规则书里搜索英文原词 Finish。",
	},
}

func seatCopyCompact(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func seatCopyHasLine(out, line string) bool {
	return strings.Contains(seatCopyCompact(out), seatCopyCompact(line))
}

func TestPinnedCopyLines(t *testing.T) {
	for _, tc := range []struct{ key, kind string }{
		{"RULE.seat_list", "list"},
		{"RULE.seat_finish", "finish"},
	} {
		for _, lang := range []string{"en", "zh"} {
			if got := messages.Line(lang, tc.key); got != seatCopyWant[tc.kind][lang] {
				t.Errorf("%s/%s = %q, want %q", tc.key, lang, got, seatCopyWant[tc.kind][lang])
			}
		}
	}
}

func TestPinnedCopyHuman(t *testing.T) {
	for _, book := range []struct {
		arg, game, kind, step string
	}{
		{"BGE", "BGE", "list", "bge rule BGE --grep= --human"},
		{"DEMO", "DEMO", "finish", "bge rule demo --grep Finish --human"},
		{"demo", "DEMO", "finish", "bge rule demo --grep Finish --human"},
	} {
		otherKind := "finish"
		if book.kind == "finish" {
			otherKind = "list"
		}
		for _, lang := range []string{"en", "zh"} {
			for _, tc := range []struct {
				name, args, key string
				exit            int
			}{
				{"ref-miss", book.arg + ":rules#2", "UNKNOWN_REF.rule_not_found", wire.ExitRejected},
				{"search-miss", "--grep=absent;echo", "EMPTY.rule_grep", wire.ExitOK},
				{"regex-miss", "--regex --grep=absent.*", "EMPTY.rule_grep", wire.ExitOK},
			} {
				t.Run(book.arg+"/"+lang+"/"+tc.name, func(t *testing.T) {
					o := pinnedCommand(t, lang, "bge rule "+book.arg+" "+tc.args+" --human")
					read := pinnedReader(t, book.game)
					var out bytes.Buffer
					exit := o.sendSeat(&out, read)
					text := out.String()
					if exit != tc.exit {
						t.Fatalf("exit = %d, want %d", exit, tc.exit)
					}
					if strings.Contains(text, "absent") || strings.Contains(text, ":rules#2") {
						t.Fatalf("echoed query: %q", text)
					}
					wantLine := seatCopyWant[book.kind][lang]
					otherLine := seatCopyWant[otherKind][lang]
					if !seatCopyHasLine(text, wantLine) {
						t.Fatalf("missing approved line %q in %q", wantLine, text)
					}
					if seatCopyHasLine(text, otherLine) {
						t.Fatalf("unexpected other line %q in %q", otherLine, text)
					}
					what := messages.Lookup(lang, tc.key, map[string]string{"game": o.Request.Game}).What
					if !strings.Contains(text, what) {
						t.Fatalf("missing what %q in %q", what, text)
					}
					if strings.Count(text, "bge ") != 1 || !strings.HasSuffix(text, book.step+"\n") {
						t.Fatalf("unexpected suggestion in %q, want suffix %q", text, book.step)
					}
					if tc.key == "EMPTY.rule_grep" {
						wantLine1 := what + " " + wantLine
						wantFull := wantLine1 + "\n" + book.step + "\n"
						if text != wantFull {
							t.Fatalf("search miss = %q, want %q", text, wantFull)
						}
					}
				})
			}

			t.Run(book.arg+"/"+lang+"/bad-regex", func(t *testing.T) {
				o := pinnedCommand(t, lang, "bge rule "+book.arg+" --regex --grep=[absent --human")
				read := pinnedReader(t, book.game)
				var out bytes.Buffer
				if exit := o.sendSeat(&out, read); exit != wire.ExitUsage {
					t.Fatalf("exit = %d, want %d", exit, wire.ExitUsage)
				}
				text := out.String()
				orig := messages.Lookup(lang, "USAGE.bad_grep_regex", map[string]string{"game": o.Request.Game})
				if !seatCopyHasLine(text, orig.What) || !seatCopyHasLine(text, orig.Why) {
					t.Fatalf("bad regex reason changed: %q", text)
				}
				for _, kind := range []string{"list", "finish"} {
					if seatCopyHasLine(text, seatCopyWant[kind][lang]) {
						t.Fatalf("unexpected seat lookup line on bad regex: %q", text)
					}
				}
				if strings.Count(text, "bge ") != 1 || !strings.HasSuffix(text, book.step+"\n") {
					t.Fatalf("unexpected suggestion in %q, want suffix %q", text, book.step)
				}
			})
		}
	}
}

type seatCopyCatalog struct{ Catalog }

func (seatCopyCatalog) Terms(string, string, string) []string { return nil }

func (seatCopyCatalog) Message(string, string, map[string]string) (messages.Text, bool) {
	return messages.Text{What: "Custom", Why: "Title reason.", Next: []string{"bge rule DEMO 1"}}, true
}

func TestPinnedCopyControls(t *testing.T) {
	noNewLines := func(t *testing.T, text string) {
		t.Helper()
		for _, lang := range []string{"en", "zh"} {
			for _, kind := range []string{"list", "finish"} {
				if seatCopyHasLine(text, seatCopyWant[kind][lang]) {
					t.Fatalf("unexpected %s/%s line in %q", lang, kind, text)
				}
			}
		}
	}

	for _, game := range []string{"BGE", "DEMO"} {
		for _, lang := range []string{"en", "zh"} {
			for _, mode := range []string{"--details", "--json", ""} {
				for _, tc := range []struct {
					name, args, key string
					exit            int
				}{
					{"ref-miss", game + ":rules#2", "UNKNOWN_REF.rule_not_found", wire.ExitRejected},
					{"search-miss", "--grep=absent", "EMPTY.rule_grep", wire.ExitOK},
				} {
					t.Run("mode/"+game+"/"+lang+"/"+tc.name+"/"+mode, func(t *testing.T) {
						o := pinnedCommand(t, lang, "bge rule "+game+" "+tc.args+" "+mode)
						read := pinnedReader(t, game)
						var reply wire.Response
						var out bytes.Buffer
						exit := o.sendSeat(&out, func(q wire.Request) wire.Response {
							reply = read(q)
							return reply
						})
						if exit != tc.exit {
							t.Fatalf("exit = %d, want %d", exit, tc.exit)
						}
						noNewLines(t, out.String())
						if mode == "--details" {
							want := messages.Lookup(lang, tc.key, map[string]string{"game": game})
							if want.Why != "" && strings.Contains(out.String(), want.Why) {
								t.Fatalf("details leaked offline why: %q", out.String())
							}
						} else {
							if reply.Reject != nil && mode == "--json" {
								step := "bge rule BGE --grep="
								if game == "DEMO" {
									step = "bge rule DEMO --grep Finish"
								}
								e := *reply.Reject
								e.Fix = []string{step}
								reply.Reject = &e
							}
							want, err := wire.Canonical(reply)
							if err != nil || !bytes.Equal(out.Bytes(), append(want, '\n')) {
								t.Fatalf("machine bytes changed: got %q, want %q", out.Bytes(), want)
							}
						}
					})
				}
			}

			t.Run("public/"+game+"/"+lang, func(t *testing.T) {
				read := pinnedReader(t, game)
				for _, args := range []string{game + ":rules#2", "--grep=absent"} {
					o := pinnedCommand(t, lang, "bge rule "+game+" "+args+" --human")
					var out bytes.Buffer
					o.Write(&out, read(o.Request), "")
					noNewLines(t, out.String())
				}
			})

			t.Run("title-override/"+game+"/"+lang, func(t *testing.T) {
				read := pinnedReader(t, game)
				for _, args := range []string{game + ":rules#2", "--grep=absent"} {
					o := pinnedCommand(t, lang, "bge rule "+game+" "+args+" --human")
					o.Catalog = seatCopyCatalog{}
					var seatOut, pubOut bytes.Buffer
					o.sendSeat(&seatOut, read)
					o.Write(&pubOut, read(o.Request), "")
					noNewLines(t, seatOut.String())
					if !bytes.Equal(seatOut.Bytes(), pubOut.Bytes()) {
						t.Fatalf("changed title override: seat %q != public %q", seatOut.String(), pubOut.String())
					}
				}
			})

			t.Run("provider-fix/"+game+"/"+lang, func(t *testing.T) {
				o := pinnedCommand(t, lang, "bge rule "+game+" "+game+":rules#2 --human")
				r := wire.Failure("UNKNOWN_REF")
				r.Reject.Fix = []string{"bge rule " + game + " 1"}
				var seatOut, pubOut bytes.Buffer
				o.sendSeat(&seatOut, func(wire.Request) wire.Response { return r })
				o.Write(&pubOut, r, "")
				noNewLines(t, seatOut.String())
				if !bytes.Equal(seatOut.Bytes(), pubOut.Bytes()) {
					t.Fatalf("changed provider fix: seat %q != public %q", seatOut.String(), pubOut.String())
				}
			})
		}
	}

	for _, lang := range []string{"en", "zh"} {
		t.Run("public-book-demo/"+lang, func(t *testing.T) {
			o := searchCopyOutput("absent")
			o.Lang = lang
			got := searchCopyBook(t, o, "")
			noNewLines(t, got)
		})
	}

	t.Run("other-commands", func(t *testing.T) {
		for _, tc := range []struct{ args, code string }{
			{"why -m m1 -s A --ref DEMO:rules#2 --human", "UNKNOWN_REF"},
			{"rule unknown missing --human", "UNSUPPORTED"},
		} {
			for _, lang := range []string{"en", "zh"} {
				o := pinnedCommand(t, lang, tc.args)
				var out bytes.Buffer
				o.sendSeat(&out, func(wire.Request) wire.Response { return wire.Failure(tc.code) })
				noNewLines(t, out.String())
			}
		}
	})
}
