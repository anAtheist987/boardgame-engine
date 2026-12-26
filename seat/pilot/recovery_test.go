package pilot

import (
	"bytes"
	"context"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func samePacket(t *testing.T, a, b wire.Request) {
	t.Helper()
	x, err1 := wire.Canonical(a)
	y, err2 := wire.Canonical(b)
	if err1 != nil || err2 != nil || !bytes.Equal(x, y) {
		t.Fatal("retry changed the packet")
	}
}

func TestLostReplyRetryAndFreshView(t *testing.T) {
	for _, fault := range []string{"lost", "wrong ID", "bad hash", "event gap", "same rev", "wrong DTO"} {
		t.Run(fault, func(t *testing.T) {
			steps := append(forced("draft.remove"),
				exchange{"draft", func(req wire.Request) wire.Response {
					r := written(req, 8)
					switch fault {
					case "lost":
						r = wire.Failure("OUTCOME_UNKNOWN")
					case "wrong ID":
						r.Receipt.CommandID = "wrong_command_id_1"
					case "bad hash":
						r.Receipt.ViewHash = "wrong"
					case "event gap":
						r.Receipt.Events[1]++
					case "same rev":
						r = written(req, 7)
					case "wrong DTO":
						r = view(8)
					}
					// No mutable request slices may survive into the retry.
					req.Action.Path[1].IDs[0] = "changed"
					return r
				}},
				exchange{"draft", func(req wire.Request) wire.Response {
					r := written(req, 8)
					r.Replayed = true
					r.Now.Where = []string{"terminal"}
					return r
				}},
				give("view", view(10, prompt(8, "strategic"))),
			)
			rec := record{}
			got := rec.run(t, Config{Count: 2}, steps...)
			samePacket(t, rec.calls[4], rec.calls[5])
			if got.Count != 1 || got.Reason != "decision" || got.Basis != "p@8" || got.Pending != nil || len(rec.wakes) != 1 {
				t.Fatal("drove from old reply")
			}
			if len(rec.rows) != 3 {
				t.Fatal("expected two attempts plus escalation")
			}
			a, b := rec.rows[0], rec.rows[1]
			if a.TraceID != b.TraceID || *a.CommandID != *b.CommandID || *a.Rejected != "OUTCOME_UNKNOWN" || b.Rejected != nil || *b.FrustrationTag != "retry" {
				t.Fatal("retry attribution")
			}
			assertPrivate(t, rec.rows)
		})
	}
}

func TestUnresolvedPacketSurvivesDeniedRetry(t *testing.T) {
	for _, code := range []string{"OUTCOME_UNKNOWN", "NOT_YOURS", "INTERNAL", "STORE_FAULT", "LEASE_HELD"} {
		rec := record{}
		got := rec.run(t, Config{Count: 3}, append(forced("draft.add"),
			give("draft", wire.Failure("OUTCOME_UNKNOWN")),
			give("draft", wire.Failure(code)))...)
		if got.Reason != "uncertain" || got.Code != code || got.Pending == nil || len(rec.wakes) != 1 || got.Count != 0 {
			t.Fatal(code)
		}
		detached := got.Pending.Request()
		detached.Action.Kind = "changed"
		samePacket(t, rec.calls[4], rec.calls[5])
		samePacket(t, rec.calls[4], got.Pending.Request())
		assertPrivate(t, got)
		assertPrivate(t, rec.rows)
	}
}

func TestStaleRefreshStartsOver(t *testing.T) {
	for i, cmd := range []string{"view", "expand", "preview", "table", "commit"} {
		if i == 0 {
			continue
		}
		t.Run(cmd, func(t *testing.T) {
			steps := append(forced("finish")[:i:i], give(cmd, wire.Failure("STALE_BASIS")),
				give("view", view(8, prompt(4, "forced"))),
				give("expand", ok(8, wire.ExpandData{Node: leaf("draft.seal")})),
				give("preview", ok(8, wire.PreviewData{})),
				give("table", ok(8, live())),
				exchange{"draft", func(req wire.Request) wire.Response { return written(req, 9) }},
			)
			rec := record{}
			got := rec.run(t, Config{}, steps...)
			if got.Count != 1 || len(rec.wakes) != 0 || len(rec.rows) != 2 || *rec.rows[0].Rejected != "STALE_BASIS" {
				t.Fatal(got.Reason)
			}
			last := rec.calls[len(rec.calls)-1]
			if last.Basis != "p@4" || last.CommandID == rec.calls[i].CommandID || last.Action.Kind != "draft.seal" {
				t.Fatal("reused stale intention")
			}
		})
	}
}

func TestStaleDriftAndRepeatBound(t *testing.T) {
	for _, ver := range []int64{3, 4} {
		steps := append(forced("finish")[:3:3],
			give("table", ok(8, live())), // visible position changed after preview
			give("view", view(8, prompt(ver, "forced"))))
		if ver == 4 {
			steps = append(steps, give("expand", wire.Failure("STALE_BASIS")))
		}
		rec := record{}
		got := rec.run(t, Config{Count: 100}, steps...)
		if got.Code != "STALE_BASIS" || got.Count != 0 || len(rec.wakes) != 1 {
			t.Fatal("expected escalation")
		}
	}
}

func TestCountAndMonotonicProgress(t *testing.T) {
	for _, rev := range []int64{7, 8} {
		steps := append(forced("finish"),
			exchange{"commit", func(req wire.Request) wire.Response { return written(req, 8) }},
			give("view", view(rev, prompt(4, "forced"))))
		if rev == 8 {
			steps = append(steps,
				give("expand", ok(8, wire.ExpandData{Node: leaf("finish")})),
				give("preview", ok(8, wire.PreviewData{})),
				give("table", ok(8, live())),
				exchange{"commit", func(req wire.Request) wire.Response { return written(req, 9) }})
		}
		rec := record{}
		got := rec.run(t, Config{Count: 2}, steps...)
		if rev == 7 {
			if got.Count != 1 || got.Code != "INTERNAL" {
				t.Fatal("accepted old view")
			}
		} else if got.Count != 2 || got.Reason != "limit" || rec.calls[4].CommandID == rec.calls[9].CommandID {
			t.Fatal("count or ID reuse")
		}
	}
}

func TestWaitIsOnlyASignal(t *testing.T) {
	end := view(7)
	end.Now.Where = []string{"terminal"}
	idle := view(7)
	idle.Now.Where = []string{"play", "terminal"}
	timeout := ok(8, wire.WaitData{TimedOut: true, View: wire.View{Prompts: []wire.Prompt{prompt(4, "forced")}}})
	ready := ok(8, wire.WaitData{View: wire.View{Prompts: []wire.Prompt{prompt(4, "forced")}}})
	for _, tc := range []struct {
		reason string
		wait   int64
		steps  []exchange
	}{
		{"terminal", 500, []exchange{give("view", end)}},
		{"waiting", 0, []exchange{give("view", idle)}},
		{"timeout", 500, []exchange{give("view", idle), give("wait", timeout)}},
		{"decision", 500, []exchange{give("view", idle), give("wait", ready), give("view", view(9, prompt(5, "strategic")))}},
		{"takeover", 500, []exchange{give("view", idle), give("wait", wire.Failure("NOT_YOURS"))}},
		{"waiting", 500, []exchange{give("view", idle), give("wait", ready), give("view", view(9))}},
		{"uncertified", 500, []exchange{give("view", ok(1, wire.ViewData{Privacy: "uncertified"}))}},
	} {
		rec := record{}
		got := rec.run(t, Config{WaitMS: tc.wait}, tc.steps...)
		if got.Reason != tc.reason || got.Count != 0 {
			t.Fatal(tc.reason)
		}
		if len(rec.calls) > 1 {
			w := rec.calls[1]
			if w.After == nil || *w.After != 7 || w.Timeout != 500 {
				t.Fatal("bad watermark")
			}
		}
	}
}

func TestCancellation(t *testing.T) {
	for _, at := range []string{"table", "commit"} {
		ctx, cancel := context.WithCancel(t.Context())
		steps := append(forced("finish"), give("commit", wire.Failure("OUTCOME_UNKNOWN")))
		got := Run(ctx, func(_ context.Context, req wire.Request) wire.Response {
			if len(steps) == 0 || steps[0].cmd != req.Cmd {
				t.Fatalf("unexpected %s", req.Cmd)
			}
			r := steps[0].reply(req)
			steps = steps[1:]
			if req.Cmd == at {
				cancel()
			}
			return r
		}, Config{Match: "m1", Seat: "A"})
		cancel()
		if at == "table" && (got.Reason != "cancelled" || len(steps) != 1 || got.Pending != nil) {
			t.Fatal("wrote after cancellation")
		}
		if at == "commit" && (got.Reason != "uncertain" || got.Pending == nil) {
			t.Fatal("lost pending intention")
		}
	}
}

func TestInvalidConfigNeverCallsTransport(t *testing.T) {
	for _, cfg := range []Config{
		{}, {Match: "m1", Seat: "A", WaitMS: 60001}, {Match: "m1", Seat: "A", Count: -1},
	} {
		got := Run(t.Context(), func(context.Context, wire.Request) wire.Response {
			t.Fatal("called handler")
			return wire.Response{}
		}, cfg)
		if got.Code != "USAGE" {
			t.Fatal("expected usage")
		}
	}
}
