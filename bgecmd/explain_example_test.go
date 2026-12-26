package bgecmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bge.invalid/engine/unstable/client"
	"bge.invalid/engine/wire"
)

type fakeExplainer struct{}

func (fakeExplainer) Explain(id, trigger, lang string) (client.Description, bool) {
	return client.Description{}, false
}

type fakeExampleExplainer struct {
	fakeExplainer
	example string
}

func (e fakeExampleExplainer) ExplainExample() string {
	return e.example
}

func isolatedExplainShell(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Chdir(home)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if ok && strings.HasPrefix(strings.ToUpper(key), "BGE_") {
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	return home
}

func runExplainHelp(t *testing.T, opts Options, args []string) string {
	t.Helper()
	var out bytes.Buffer
	if got := opts.Run(t.Context(), args, nil, &out); got != wire.ExitOK {
		t.Fatalf("%q returned exit %d, want %d (output=%q)", args, got, wire.ExitOK, out.String())
	}
	return out.String()
}

func TestExplainExample(t *testing.T) {
	for _, lang := range []string{"en", "zh"} {
		t.Run(lang, func(t *testing.T) {
			stock := client.Output{Lang: lang, Command: "explain"}.ProcessHelp()
			helpArgs := []string{"explain", "--help", "--lang", lang}

			t.Run("valid", func(t *testing.T) {
				isolatedExplainShell(t)
				cases := []struct {
					name    string
					game    string
					example string
				}{
					{name: "qualified_item_and_trigger", game: "imperium", example: "leader/paul_atreides passive"},
					{name: "unqualified_selector", game: "sample", example: "paul_atreides"},
					{name: "unqualified_selector_with_trigger", game: "sample", example: "paul_atreides passive"},
					{name: "qualified_item_without_trigger", game: "sample", example: "leader/paul_atreides"},
					{name: "valid_id_punctuation", game: "sample.v1", example: "kind-1:a/face_2.b trigger-3:c"},
				}
				for _, tc := range cases {
					t.Run(tc.name, func(t *testing.T) {
						opts := Options{
							Explainers: map[string]client.Explainer{
								tc.game: fakeExampleExplainer{example: tc.example},
							},
						}
						want := stock + "  bge explain " + tc.game + " " + tc.example + " --lang " + lang + " --human\n"
						got := runExplainHelp(t, opts, helpArgs)
						if got != want {
							t.Errorf("got %q, want %q", got, want)
						}
					})
				}
			})

			t.Run("omitted", func(t *testing.T) {
				t.Run("nil_explainers", func(t *testing.T) {
					isolatedExplainShell(t)
					got := runExplainHelp(t, Options{}, helpArgs)
					if got != stock {
						t.Errorf("got %q, want %q", got, stock)
					}
				})

				t.Run("example_free_explainer", func(t *testing.T) {
					isolatedExplainShell(t)
					opts := Options{
						Explainers: map[string]client.Explainer{
							"alpha": fakeExplainer{},
						},
					}
					got := runExplainHelp(t, opts, helpArgs)
					if got != stock {
						t.Errorf("got %q, want %q", got, stock)
					}
				})

				for _, env := range []string{"BGE_SEAT", "BGE_MATCH", "BGE_ENDPOINT"} {
					t.Run("partial_binding_"+env, func(t *testing.T) {
						isolatedExplainShell(t)
						t.Setenv(env, "")
						opts := Options{
							Explainers: map[string]client.Explainer{
								"imperium": fakeExampleExplainer{example: "leader/paul_atreides passive"},
							},
						}
						got := runExplainHelp(t, opts, helpArgs)
						if got != stock {
							t.Errorf("got %q, want %q", got, stock)
						}
					})
				}

				t.Run("partial_binding_seat_file", func(t *testing.T) {
					home := isolatedExplainShell(t)
					if err := os.WriteFile(filepath.Join(home, ".bge-seat"), []byte{}, 0o600); err != nil {
						t.Fatal(err)
					}
					opts := Options{
						Explainers: map[string]client.Explainer{
							"imperium": fakeExampleExplainer{example: "leader/paul_atreides passive"},
						},
					}
					got := runExplainHelp(t, opts, helpArgs)
					if got != stock {
						t.Errorf("got %q, want %q", got, stock)
					}
				})

				t.Run("non_human_and_other_help", func(t *testing.T) {
					isolatedExplainShell(t)
					opts := Options{
						Explainers: map[string]client.Explainer{
							"imperium": fakeExampleExplainer{example: "leader/paul_atreides passive"},
						},
					}
					for _, args := range [][]string{
						{"explain", "--help", "--json", "--lang", lang},
						{"rule", "--help", "--lang", lang},
					} {
						got := runExplainHelp(t, opts, args)
						if strings.Contains(got, "leader/paul_atreides") {
							t.Errorf("example leaked into %q: %q", args, got)
						}
					}
				})
			})

			t.Run("stable_selection", func(t *testing.T) {
				isolatedExplainShell(t)
				want := stock + "  bge explain alpha leader/paul_atreides passive --lang " + lang + " --human\n"
				for range 10 {
					optsA := Options{
						Explainers: map[string]client.Explainer{
							"gamma": fakeExampleExplainer{example: "gamma_item"},
							"alpha": fakeExampleExplainer{example: "leader/paul_atreides passive"},
							"beta":  fakeExampleExplainer{example: "beta_item"},
						},
					}
					optsB := Options{
						Explainers: map[string]client.Explainer{
							"beta":  fakeExampleExplainer{example: "beta_item"},
							"gamma": fakeExampleExplainer{example: "gamma_item"},
							"alpha": fakeExampleExplainer{example: "leader/paul_atreides passive"},
						},
					}
					if got := runExplainHelp(t, optsA, helpArgs); got != want {
						t.Fatalf("order A got %q, want %q", got, want)
					}
					if got := runExplainHelp(t, optsB, helpArgs); got != want {
						t.Fatalf("order B got %q, want %q", got, want)
					}
				}

				optsSkipExampleFree := Options{
					Explainers: map[string]client.Explainer{
						"aaa":   fakeExplainer{},
						"beta":  fakeExampleExplainer{example: "leader/paul_atreides passive"},
						"gamma": fakeExampleExplainer{example: "gamma_item"},
					},
				}
				wantSkip := stock + "  bge explain beta leader/paul_atreides passive --lang " + lang + " --human\n"
				if got := runExplainHelp(t, optsSkipExampleFree, helpArgs); got != wantSkip {
					t.Errorf("skip example-free got %q, want %q", got, wantSkip)
				}
			})

			t.Run("rejected", func(t *testing.T) {
				isolatedExplainShell(t)
				overlong := strings.Repeat("a", 97)
				cases := []struct {
					name    string
					game    string
					example string
				}{
					// Blank spellings.
					{name: "blank_empty", game: "imperium", example: ""},
					{name: "blank_spaces", game: "imperium", example: "   "},
					{name: "blank_tab", game: "imperium", example: "\t"},
					{name: "blank_newline", game: "imperium", example: "\n"},
					// Malformed slashes.
					{name: "slash_leading", game: "imperium", example: "/paul_atreides"},
					{name: "slash_trailing", game: "imperium", example: "leader/"},
					{name: "slash_extra_segment", game: "imperium", example: "leader/paul/extra"},
					{name: "slash_double", game: "imperium", example: "leader//paul"},
					{name: "slash_only", game: "imperium", example: "/"},
					{name: "slash_trailing_with_item", game: "imperium", example: "leader/paul_atreides/"},
					// Multiple lines.
					{name: "multiline_second_command", game: "imperium", example: "leader/paul_atreides passive\nbge help"},
					{name: "multiline_split_trigger", game: "imperium", example: "leader/paul_atreides\npassive"},
					{name: "multiline_trailing_lf", game: "imperium", example: "leader/paul_atreides passive\n"},
					{name: "multiline_leading_lf", game: "imperium", example: "\nleader/paul_atreides passive"},
					{name: "multiline_trailing_crlf", game: "imperium", example: "leader/paul_atreides passive\r\n"},
					// Embedded control characters.
					{name: "control_escape_csi", game: "imperium", example: "leader/paul\x1b[31m_atreides passive"},
					{name: "control_nul", game: "imperium", example: "leader/paul\x00_atreides"},
					{name: "control_bel", game: "imperium", example: "leader/paul\x07_atreides passive"},
					{name: "control_tab", game: "imperium", example: "leader/paul_atreides\tpassive"},
					{name: "control_del", game: "imperium", example: "leader/paul\x7f_atreides"},
					// Extra flags and tokens.
					{name: "extra_flag_json", game: "imperium", example: "leader/paul_atreides passive --json"},
					{name: "extra_flag_human", game: "imperium", example: "leader/paul_atreides --human"},
					{name: "leading_flag", game: "imperium", example: "--lang en leader/paul_atreides passive"},
					{name: "extra_token", game: "imperium", example: "leader/paul_atreides passive extra"},
					// Whitespace between commands / boundaries.
					{name: "double_space", game: "imperium", example: "leader/paul_atreides  passive"},
					{name: "leading_space", game: "imperium", example: " leader/paul_atreides passive"},
					{name: "trailing_space", game: "imperium", example: "leader/paul_atreides passive "},
					{name: "vertical_tab", game: "imperium", example: "leader/paul_atreides\vpassive"},
					{name: "form_feed", game: "imperium", example: "leader/paul_atreides\fpassive"},
					// Invalid wire.ValidID components.
					{name: "selector_leading_dot", game: "imperium", example: ".leader/paul_atreides"},
					{name: "face_leading_dot", game: "imperium", example: "leader/.paul_atreides"},
					{name: "trigger_leading_dot", game: "imperium", example: "leader/paul_atreides .passive"},
					{name: "selector_semicolon", game: "imperium", example: "leader/paul;rm"},
					{name: "selector_bang", game: "imperium", example: "leader/paul_atreides!"},
					{name: "face_overlong", game: "imperium", example: "leader/" + overlong},
					{name: "trigger_overlong", game: "imperium", example: "leader/paul " + overlong},
					// Invalid game IDs.
					{name: "game_empty", game: "", example: "leader/paul_atreides passive"},
					{name: "game_space", game: "bad game", example: "leader/paul_atreides passive"},
					{name: "game_slash", game: "bad/game", example: "leader/paul_atreides passive"},
					{name: "game_leading_dash", game: "-bad", example: "leader/paul_atreides passive"},
					{name: "game_leading_dot", game: ".bad", example: "leader/paul_atreides passive"},
					{name: "game_newline", game: "bad\ngame", example: "leader/paul_atreides passive"},
					{name: "game_escape_csi", game: "bad\x1b[31m", example: "leader/paul_atreides passive"},
					{name: "game_tab", game: "bad\tgame", example: "leader/paul_atreides passive"},
					{name: "game_overlong", game: overlong, example: "leader/paul_atreides passive"},
				}
				for _, tc := range cases {
					t.Run(tc.name, func(t *testing.T) {
						opts := Options{
							Explainers: map[string]client.Explainer{
								tc.game: fakeExampleExplainer{example: tc.example},
							},
						}
						got := runExplainHelp(t, opts, helpArgs)
						if got != stock {
							t.Errorf("game=%q example=%q: got %q, want %q", tc.game, tc.example, got, stock)
						}
					})
				}
			})
		})
	}
}
