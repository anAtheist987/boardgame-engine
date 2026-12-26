package bgecmd

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/client/messages"
	"bge.invalid/engine/unstable/transport"
)

// protocolCodes mirrors the registered wire error table in engine/kernel/wire/errors.go.
var protocolCodes = []struct {
	code string
	key  string // expected contextual key for `view -m m1 -s A` when overridden
}{
	{code: "INTERNAL", key: "INTERNAL"},
	{code: "OUTCOME_UNKNOWN", key: "OUTCOME_UNKNOWN"},
	{code: "STORE_FAULT", key: "STORE_FAULT"},
	{code: "RULES_PINNED", key: "RULES_PINNED"},
	{code: "PROVIDER_FAULT", key: "PROVIDER_FAULT"},
	{code: "ID_REUSE", key: "ID_REUSE"},
	{code: "EXISTS", key: "EXISTS"},
	{code: "UNDO_FLOOR", key: "UNDO_FLOOR"},
	{code: "BAD_CURSOR", key: "BAD_CURSOR"},
	{code: "UNKNOWN_REF", key: "UNKNOWN_REF"},
	{code: "UNSUPPORTED", key: "UNSUPPORTED"},
	{code: "LEASE_HELD", key: "LEASE_HELD"},
	{code: "ORDER_BLOCKED", key: "ORDER_BLOCKED"},
	{code: "CONFIRM_REQUIRED", key: "CONFIRM_REQUIRED"},
	{code: "STALE_BASIS", key: "STALE_BASIS"},
	{code: "NOT_YOURS", key: "NOT_YOURS.wrong_match_or_seat"},
	{code: "USAGE", key: "USAGE.view_missing_flags"},
	{code: "MISSING_COMMAND_ID", key: "MISSING_COMMAND_ID"},
}

// clientAndGameCodes covers the remaining registered codes in
// engine/unstable/client/messages/codes.go that are not emitted by wire.Failure.
var clientAndGameCodes = []string{
	"ILLEGAL_ACTION",
	"ILLEGAL_PREFIX",
	"INVALID_CONFIG",
	"NO_OPTION",
	"NO_RULES",
	"OPTION_TOO_LARGE",
	"SHOW_REQUIRED",
	"STATE_UNREADABLE",
}

var (
	errLeakPattern = regexp.MustCompile(`(?i)BGE:wire#|\b(internal|outcome_unknown|store_fault|rules_pinned|provider_fault|id_reuse|undo_floor|bad_cursor|unknown_ref|lease_held|order_blocked|confirm_required|stale_basis|not_yours|missing_command_id|goroutine|panic:)\b|\.go:\d+`)
	unfilledSlot   = regexp.MustCompile(`\{[a-z_]+\}`)
)

func hasHanRune(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) })
}

func isUsableStep(step string) bool {
	trimmed := strings.TrimSpace(step)
	if trimmed == "" {
		return false
	}
	// A bare "retry" without context or command is not actionable recovery.
	return !strings.EqualFold(trimmed, "retry") && !strings.EqualFold(trimmed, "try again")
}

func TestRegisteredWireErrorsHumanAndJSON(t *testing.T) {
	fields := map[string]string{"match": "m1", "seat": "A", "game": "demo", "command": "view"}
	for _, tc := range protocolCodes {
		code, key := tc.code, tc.key
		t.Run(code, func(t *testing.T) {
			if !messages.Known(code) {
				t.Fatalf("protocol code %s is missing from message registry", code)
			}
			freshShell(t)
			ln, err := transport.Listen("")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			stopped := make(chan error, 1)
			go func() {
				stopped <- transport.Serve(ctx, ln, func(_ context.Context, _ wire.Request) wire.Response {
					return wire.Failure(code)
				})
			}()
			t.Cleanup(func() {
				cancel()
				_ = ln.Close()
				if err := <-stopped; err != nil {
					t.Errorf("server for %s did not stop cleanly: %v", code, err)
				}
			})
			t.Setenv("BGE_ENDPOINT", ln.Addr().String())
			wantExit := wire.ExitCode(code)

			for _, lang := range []string{"en", "zh"} {
				t.Setenv("BGE_LANG", lang)

				// Check --human plain recovery text.
				var human bytes.Buffer
				if exit := run(ctx, []string{"view", "-m", "m1", "-s", "A", "--human"}, nil, &human); exit != wantExit {
					t.Fatalf("%s (%s --human) exit %d, want %d: %s", code, lang, exit, wantExit, human.String())
				}
				text := human.String()
				if strings.TrimSpace(text) == "" {
					t.Fatalf("%s (%s --human) returned blank output", code, lang)
				}
				if found := errLeakPattern.FindString(text); found != "" {
					t.Fatalf("%s (%s --human) leaked internal detail %q in %q", code, lang, found, text)
				}
				if found := unfilledSlot.FindString(text); found != "" {
					t.Fatalf("%s (%s --human) left unfilled placeholder %q in %q", code, lang, found, text)
				}
				wantHuman := messages.Lookup(lang, key, fields)
				if lang == "zh" && !hasHanRune(text) {
					t.Fatalf("%s (zh --human) fell back to non-Chinese text: %q", code, text)
				}
				if len(wantHuman.Next) == 0 {
					t.Fatalf("%s (%s --human) has no recovery steps", code, lang)
				}
				for _, step := range wantHuman.Next {
					if !isUsableStep(step) {
						t.Fatalf("%s (%s --human) has unusable recovery step %q", code, lang, step)
					}
					if !strings.Contains(text, step) {
						t.Errorf("%s (%s --human) omitted recovery step %q in %q", code, lang, step, text)
					}
				}

				// Check --json fix recovery entries.
				var raw bytes.Buffer
				if exit := run(ctx, []string{"view", "-m", "m1", "-s", "A", "--json"}, nil, &raw); exit != wantExit {
					t.Fatalf("%s (%s --json) exit %d, want %d: %s", code, lang, exit, wantExit, raw.String())
				}
				line := raw.Bytes()
				if bytes.Count(line, []byte{'\n'}) != 1 {
					t.Fatalf("%s (%s --json) must return one line: %q", code, lang, raw.String())
				}
				resp, err := wire.DecodeResponse(line)
				if err != nil {
					t.Fatalf("%s (%s --json) invalid response: %v (%q)", code, lang, err, raw.String())
				}
				if resp.Reject == nil || resp.Reject.Code != code {
					t.Fatalf("%s (%s --json) changed reject code: %+v", code, lang, resp.Reject)
				}
				if len(resp.Reject.Fix) == 0 {
					t.Fatalf("%s (%s --json) returned empty fix", code, lang)
				}
				for _, fix := range resp.Reject.Fix {
					if !isUsableStep(fix) {
						t.Fatalf("%s (%s --json) returned unusable fix %q", code, lang, fix)
					}
					if found := unfilledSlot.FindString(fix); found != "" {
						t.Fatalf("%s (%s --json) left unfilled placeholder %q in %q", code, lang, found, fix)
					}
				}
				wantJSON := messages.Program(lang, key, fields)
				if len(wantJSON.Next) == 0 {
					t.Fatalf("%s (%s --json) program lookup has no next steps", code, lang)
				}
			}
		})
	}
}

func TestRegisteredClientAndGameErrors(t *testing.T) {
	fields := map[string]string{"match": "m1", "seat": "A", "game": "demo", "command": "turn"}
	for _, code := range clientAndGameCodes {
		t.Run(code, func(t *testing.T) {
			if !messages.Known(code) {
				t.Fatalf("code %s is missing from message registry", code)
			}
			for _, lang := range []string{"en", "zh"} {
				tr := messages.Lookup(lang, code, fields)
				if strings.TrimSpace(tr.What) == "" {
					t.Fatalf("%s (%s) missing what text", code, lang)
				}
				if found := unfilledSlot.FindString(tr.What + " " + tr.Why); found != "" {
					t.Fatalf("%s (%s) left unfilled placeholder %q", code, lang, found)
				}
				if lang == "zh" && !hasHanRune(tr.What) {
					t.Fatalf("%s (zh) what text is not localized: %q", code, tr.What)
				}
				if len(tr.Next) == 0 {
					t.Fatalf("%s (%s) missing recovery steps", code, lang)
				}
				for _, step := range tr.Next {
					if !isUsableStep(step) {
						t.Fatalf("%s (%s) unusable recovery step %q", code, lang, step)
					}
					if found := unfilledSlot.FindString(step); found != "" {
						t.Fatalf("%s (%s) unfilled placeholder %q in step %q", code, lang, found, step)
					}
				}
			}
		})
	}
}

func TestLocalUsageAndMissingCommandIDRecovery(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantCode string
		wantNext string
	}{
		{
			name:     "missing_command_id_undo",
			args:     []string{"undo", "-m", "m1", "-s", "A", "--basis", "ctl.undo@2", "--to", "1"},
			wantCode: "MISSING_COMMAND_ID",
			wantNext: "bge commit --help",
		},
		{
			name:     "view_missing_flags",
			args:     []string{"view"},
			wantCode: "USAGE",
			wantNext: "bge view --help",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			freshShell(t)
			for _, lang := range []string{"en", "zh"} {
				t.Setenv("BGE_LANG", lang)

				var human bytes.Buffer
				if exit := run(t.Context(), append(append([]string(nil), tc.args...), "--human"), nil, &human); exit != wire.ExitUsage {
					t.Fatalf("%s (%s --human) exit %d, want %d: %s", tc.name, lang, exit, wire.ExitUsage, human.String())
				}
				if !strings.Contains(human.String(), tc.wantNext) {
					t.Fatalf("%s (%s --human) missing next command %q in %q", tc.name, lang, tc.wantNext, human.String())
				}
				if lang == "zh" && !hasHanRune(human.String()) {
					t.Fatalf("%s (zh --human) missing Chinese text: %q", tc.name, human.String())
				}
				if found := errLeakPattern.FindString(human.String()); found != "" {
					t.Fatalf("%s (%s --human) leaked %q in %q", tc.name, lang, found, human.String())
				}

				var raw bytes.Buffer
				if exit := run(t.Context(), append(append([]string(nil), tc.args...), "--json"), nil, &raw); exit != wire.ExitUsage {
					t.Fatalf("%s (%s --json) exit %d, want %d: %s", tc.name, lang, exit, wire.ExitUsage, raw.String())
				}
				resp, err := wire.DecodeResponse(raw.Bytes())
				if err != nil || resp.Reject == nil || resp.Reject.Code != tc.wantCode {
					t.Fatalf("%s (%s --json) unexpected response: err=%v reject=%+v", tc.name, lang, err, resp.Reject)
				}
				if !strings.Contains(strings.Join(resp.Reject.Fix, "\n"), tc.wantNext) {
					t.Fatalf("%s (%s --json) fix missing %q: %v", tc.name, lang, tc.wantNext, resp.Reject.Fix)
				}
			}
		})
	}
}
