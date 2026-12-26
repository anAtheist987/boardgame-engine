package bgecmd

import (
	"bytes"
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/seat/launcher"
	"bge.invalid/engine/unstable/transport"
)

func pilotRelay(t *testing.T, role launcher.Role, upstream transport.Handler) string {
	t.Helper()
	b := launcher.Binding{Match: "m", Seat: "A", Role: role,
		Revoked: make(chan struct{}), Expires: time.Now().Add(15 * time.Second)}
	s, err := launcher.StartRelay(t.Context(), b, upstream)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s.Endpoint()
}

func TestPilotBindings(t *testing.T) {
	t.Chdir(t.TempDir())
	never := func(context.Context, wire.Request) wire.Response {
		t.Error("invalid binding reached upstream")
		return wire.Failure("NOT_YOURS")
	}
	deny := func(args string) {
		t.Helper()
		if exit, r := invoke(t, "pilot "+args, ""); exit != 4 || r.Reject.Code != "NOT_YOURS" {
			t.Fatal("expected uniform denial")
		}
	}
	for _, role := range []launcher.Role{launcher.Principal, launcher.Referee, launcher.Observer} {
		t.Setenv("BGE_ENDPOINT", pilotRelay(t, role, never))
		deny("-m m -s A")
	}
	t.Setenv("BGE_ENDPOINT", pilotRelay(t, launcher.Delegate, never))
	deny("-m m -s B")
	deny("-m other -s A")
	if err := os.WriteFile(".bge-seat", []byte(pilotRelay(t, launcher.Delegate, never)), 0600); err != nil {
		t.Fatal(err)
	}
	deny("-m m -s A")
	var help bytes.Buffer
	if run(t.Context(), []string{"pilot", "--help"}, nil, &help) != 0 ||
		!strings.Contains(help.String(), "--wait-ms") || strings.Contains(help.String(), "--json-stdin") {
		t.Fatal("pilot help must be local and specific to its flags")
	}
}

func pilotReply(data wire.Data) wire.Response {
	return wire.Response{V: 1, OK: true, Rev: 1, Now: wire.Now{Where: []string{"play"}}, Data: data}
}

func TestPilotIdle(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	t.Setenv("BGE_ENDPOINT", pilotRelay(t, launcher.Delegate, func(call context.Context, r wire.Request) wire.Response {
		switch r.Cmd {
		case "view":
			return pilotReply(wire.ViewData{Privacy: "certified"})
		case "wait":
			if r.After == nil || *r.After != 1 {
				t.Error("lost the seat watermark")
			}
			switch r.Timeout {
			case 250:
				return pilotReply(wire.WaitData{TimedOut: true})
			case 60000:
				cancel()
				<-call.Done()
				return wire.Failure("INTERNAL")
			}
		}
		t.Error("unexpected request while idle")
		return wire.Failure("INTERNAL")
	}))
	for _, tc := range []struct {
		flags, reason string
		exit          int
	}{
		{"", "waiting", 0},
		{"--wait-ms 250", "timeout", 0},
		{"--wait-ms 60000", "cancelled", 1},
	} {
		var out bytes.Buffer
		exit := run(ctx, strings.Fields("pilot -m m -s A "+tc.flags), nil, &out)
		if exit != tc.exit || out.String() != `{"count":0,"reason":"`+tc.reason+`"}`+"\n" {
			t.Fatalf("expected %s, exit %d", tc.reason, exit)
		}
	}
}

func TestPilotLostWrite(t *testing.T) {
	for _, retry := range []string{"replay", "NOT_YOURS", "OUTCOME_UNKNOWN"} {
		t.Run(retry, func(t *testing.T) {
			t.Chdir(t.TempDir())
			var mu sync.Mutex
			var writes [][]byte
			var calls []string
			refs := wire.Refs{"DEMO:rules#1"}
			t.Setenv("BGE_ENDPOINT", pilotRelay(t, launcher.Delegate, func(_ context.Context, req wire.Request) wire.Response {
				mu.Lock()
				defer mu.Unlock()
				calls = append(calls, req.Cmd)
				switch req.Cmd {
				case "view":
					p := wire.Prompt{ID: "p1", Ver: 1, Seat: "A", Join: "ordered", Tags: []string{"forced"}, RuleRef: refs}
					return pilotReply(wire.ViewData{Privacy: "certified", View: wire.View{Prompts: []wire.Prompt{p}}})
				case "expand":
					one := int64(1)
					path := wire.Path{{Name: "kind", IDs: []string{"finish"}}}
					return pilotReply(wire.ExpandData{Node: wire.ActionNode{
						Slot:    wire.Slot{Name: "kind", Kind: "enum", RuleRef: refs},
						Options: []wire.Option{{ID: "finish", Label: "private", Path: path, Leaf: true}},
						Total:   &one, Completeness: "exact",
					}})
				case "preview":
					// Resolving again would now fail, including on the retry.
					if err := os.WriteFile(".bge-seat", []byte("invalid"), 0600); err != nil {
						t.Error(err)
					}
					return pilotReply(wire.PreviewData{})
				case "table":
					return pilotReply(wire.StatusData{Delegated: true, Policy: wire.Policy{Enabled: true, Level: "L1"}})
				case "commit":
					packet, err := wire.Canonical(req)
					if err != nil || !wire.ValidCommandID(req.CommandID) {
						t.Error("bad write")
					}
					writes = append(writes, packet)
					if len(writes) == 1 {
						return wire.Failure("OUTCOME_UNKNOWN")
					}
					if retry != "replay" {
						return wire.Failure(retry)
					}
					data := wire.WriteData{Events: []wire.StreamEvent{{EventID: 2, Rev: 2,
						Event: wire.VisibleEvent{Kind: "ended", Source: "engine", RuleRef: refs}}}}
					hash, _ := wire.Digest(data.View)
					r := pilotReply(data)
					r.Replayed, r.Rev = true, 2
					r.Receipt = &wire.CommitReceipt{CommandID: req.CommandID, Rev: 2, Events: [2]int64{2, 2}, ViewHash: hash}
					return r
				}
				return wire.Failure("INTERNAL")
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var out bytes.Buffer
			exit := run(ctx, strings.Fields("pilot -m m -s A"), nil, &out)
			mu.Lock()
			defer mu.Unlock()
			if strings.Join(calls, " ") != "view expand preview table commit commit" ||
				len(writes) != 2 || !bytes.Equal(writes[0], writes[1]) {
				t.Fatalf("expected one identical retry, calls %v", calls)
			}
			want, status := `{"code":"OUTCOME_UNKNOWN","count":0,"reason":"uncertain"}`, 1
			if retry == "replay" {
				want, status = `{"count":1,"reason":"limit"}`, 0
			}
			if out.String() != want+"\n" || exit != status {
				t.Fatalf("unsafe or incorrect result, exit %d", exit)
			}
		})
	}
}
