package bgecmd

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"bge.invalid/engine/plugin"
	"bge.invalid/engine/unstable/client"
	"bge.invalid/engine/wire"
)

func TestWireHelp(t *testing.T) {
	// Help is local, even with an unusable endpoint and an invalid game.
	t.Setenv("BGE_ENDPOINT", "private-endpoint")
	call := func(exit int, args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		if got := Run(t.Context(), args, nil, &out, plugin.Game{}); got != exit || !json.Valid(out.Bytes()) ||
			bytes.Contains(out.Bytes(), []byte("private-")) || bytes.Count(out.Bytes(), []byte{'\n'}) != 1 {
			t.Fatalf("%q: exit %d, %s", args, got, out.String())
		}
		return out.Bytes()
	}
	var index struct {
		Commands []string
		Next     string
		Wire     int
	}
	if err := json.Unmarshal(call(0, "help", "--json"), &index); err != nil || index.Next != "bge help view --json" || index.Wire != wire.Version {
		t.Fatal(index, err)
	}
	// Derive coverage independently from the public contract, including all table variants.
	raw, err := os.ReadFile("../contracts/v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct{ Kind, Input string }
	if err = json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, cmd := range index.Commands {
		var h struct {
			Cmd, Next, Run, Retry string
			Examples              []json.RawMessage
		}
		if err = json.Unmarshal(call(0, "--json", "help", cmd), &h); err != nil || h.Cmd != cmd || h.Next == "" || len(h.Examples) == 0 || h.Run != "bge "+cmd+" --json-stdin" {
			t.Fatal(cmd, h, err)
		}
		for _, raw := range h.Examples {
			inv, code := client.Parse(strings.Fields(h.Run)[1:], bytes.NewReader(raw))
			if code != "" || inv.Request.Cmd != cmd {
				t.Fatalf("%s: %s", raw, code)
			}
			if inv.Request.IsWrite() && !strings.Contains(h.Retry, "OUTCOME_UNKNOWN") {
				t.Fatal("missing recovery", cmd)
			}
			seen[cmd+"/"+inv.Request.Op] = true
		}
	}
	for _, v := range vectors {
		if v.Kind != "request" {
			continue
		}
		r, err := wire.DecodeRequest([]byte(v.Input))
		if err == nil && (!seen[r.Cmd+"/"+r.Op] || !slices.Contains(index.Commands, r.Cmd)) {
			t.Errorf("missing %s %s", r.Cmd, r.Op)
		}
	}
	if !bytes.Contains(call(wire.ExitUsage, "help", "private-topic", "--json"), []byte("bge help --json")) {
		t.Fatal("missing recovery")
	}
}
