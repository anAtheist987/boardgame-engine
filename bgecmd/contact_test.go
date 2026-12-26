package bgecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/client"
	"bge.invalid/engine/unstable/client/messages"
	"bge.invalid/engine/unstable/transport"
)

func freshShell(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Chdir(home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("BGE_LANG", "en")
	for _, k := range []string{"BGE_ENDPOINT", "BGE_SEAT", "BGE_MATCH"} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
}

func TestContact(t *testing.T) {
	freshShell(t)
	check := func(want int, cli string, terms ...string) string {
		t.Helper()
		var buf bytes.Buffer
		if exit := run(t.Context(), strings.Fields(cli), nil, &buf); exit != want {
			t.Fatalf("%s exit %d: %s", cli, exit, &buf)
		}
		for _, term := range terms {
			if !strings.Contains(buf.String(), term) {
				t.Fatalf("expected %q in %s", term, &buf)
			}
		}
		return buf.String()
	}
	const view = "view -m m1 -s A"
	raw, _ := wire.Canonical(wire.Failure("NOT_YOURS"))
	if check(4, view) != string(raw)+"\n" {
		t.Fatal("implicit pipe changed")
	}
	check(4, view+" --json", "bge start demo")
	check(4, view+" --human", "bge start demo")
	check(0, "rule demo 1 --human", "Finish the demo")
	check(0, "rule demo --grep Finish", "DEMO:rules#1")
	check(0, "rule demo --human", "bge rule demo 1")
	check(2, "rule demo missing --human", "bge rule demo")
	check(1, "rule his 13.1 --human", "rulebook", "rulings")
	check(5, "typo --human", "bge")
	t.Setenv("BGE_LANG", "zh")
	check(4, view+" --human", messages.Lookup("zh", "NOT_YOURS.no_table_view_human", nil).What)
	check(4, view+" --human --lang en", messages.Lookup("en", "NOT_YOURS.no_table_view_human", nil).What)
	check(0, "--help", client.Welcome("zh"))
	t.Setenv("BGE_LANG", "en")
	t.Setenv("BGE_MATCH", "m1")
	check(4, view+" --human", "folder")
	check(4, "rule demo 1 --human", "folder")
	check(4, "start demo", "clean folder")
	if _, err := os.Stat(filepath.Join(".bge", "demo")); !os.IsNotExist(err) {
		t.Fatal("opened private table from bound shell")
	}
	ln, err := transport.Listen("")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BGE_ENDPOINT", ln.Addr().String())
	ln.Close()
	check(1, view+" --human", "stopped", "restart")
	check(1, "rule demo 1 --human", "stopped")
}

type interruptInput struct{ cancel context.CancelFunc }

func (r interruptInput) Read([]byte) (int, error) { r.cancel(); return 0, context.Canceled }

func TestInterruptResume(t *testing.T) {
	freshShell(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	args := []string{"start", "demo"}
	if code := run(ctx, args, interruptInput{cancel}, &out); code != 0 || !strings.Contains(out.String(), "bge start demo") {
		t.Fatalf("cancel exit %d %s", code, &out)
	}
	out.Reset()
	if code := run(t.Context(), args, strings.NewReader("1\ny\nq\n"), &out); code != 0 || !strings.Contains(out.String(), "Undo the last move") {
		t.Fatalf("resume exit %d %s", code, &out)
	}
}

// Exercise the process parsers that live outside client.Parse. A fresh
// directory, no binding and help-only service commands keep this local.
func TestCatalogueProcesses(t *testing.T) {
	var examples []string
	for _, lang := range []string{"en", "zh", "extra"} {
		b, err := os.ReadFile("../unstable/client/messages/" + lang + ".json")
		var entries map[string]messages.Text
		if err != nil || json.Unmarshal(b, &entries) != nil {
			t.Fatal(lang)
		}
		for key := range entries {
			msg := messages.Lookup(lang, key, map[string]string{"match": "m1", "seat": "A", "game": "demo", "command": "view"})
			examples = append(examples, msg.Next...)
		}
	}
	freshShell(t)
	for _, line := range examples {
		cmd, ok := strings.CutPrefix(line, "bge ")
		if !ok {
			continue
		}
		args := strings.Fields(cmd)
		if len(args) == 0 {
			t.Fatal(line)
		}
		switch args[0] {
		case "serve", "operator":
			if cmd != "serve --replay --help" && cmd != "serve --help" && cmd != "operator --help" {
				t.Fatalf("unreviewed service example %s", line)
			}
		case "turn", "play":
		default:
			continue
		}
		code := run(t.Context(), args, strings.NewReader(""), io.Discard)
		if code != wire.ExitOK && code != wire.ExitNotYours {
			t.Errorf("invalid example %s", line)
		}
	}
}

type sampleDescription struct{}

func (sampleDescription) Explain(id, trigger, lang string) (client.Description, bool) {
	return client.Description{Name: "Sample", Text: "Public detail", RuleRef: "DEMO:rules#1"}, id == "space/one" && trigger == "enter" && lang == "zh"
}

func TestPublicDescription(t *testing.T) {
	freshShell(t)
	opts := Options{Explainers: map[string]client.Explainer{"sample": sampleDescription{}}}
	args := strings.Fields("explain sample space/one enter --lang=zh --human")
	var out bytes.Buffer
	if opts.Run(t.Context(), args, nil, &out) != 0 || !strings.Contains(out.String(), "Public detail") {
		t.Fatal(out.String())
	}
	t.Setenv("BGE_SEAT", "A")
	out.Reset()
	if opts.Run(t.Context(), args, nil, &out) != wire.ExitRejected || strings.Contains(out.String(), "Public detail") {
		t.Fatal("bound session used the unpinned provider")
	}
}
