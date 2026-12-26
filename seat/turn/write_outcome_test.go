package turn

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"bge.invalid/engine/seat"
	"bge.invalid/engine/wire"
)

type writeOutcome string

const (
	noNewWrite      writeOutcome = ""
	freshWrite      writeOutcome = "fresh"
	replayProof     writeOutcome = "replayed"
	illegalWrite    writeOutcome = "illegal"
	otherRefusal    writeOutcome = "other"
	unresolvedWrite writeOutcome = "unresolved"
)

// A trusted adapter wraps the bound handler anew for each Shell invocation.
// Read the single disposition after Shell returns. Only freshWrite and
// illegalWrite enter the write denominator. Keep this separate from the
// text writer and never forward the observation to the seat.
func observeWrite(bound seat.Handler, outcome *writeOutcome) seat.Handler {
	*outcome = noNewWrite
	var id string
	var rev int64
	var previewed bool
	return func(ctx context.Context, q wire.Request) wire.Response {
		r := bound(ctx, q)
		// act previews at the live revision. Recovery calls settle before
		// any preview, even when invoked by another "do".
		switch q.Cmd {
		case "view":
			rev = r.Rev
		case "preview":
			previewed = r.OK && seat.Matches(q, r)
		}
		if !previewed || (q.Cmd != "commit" && q.Cmd != "draft") {
			return r
		}

		first := id == ""
		if first {
			id, *outcome = q.CommandID, unresolvedWrite
		}
		if q.CommandID != id || *outcome != unresolvedWrite || !seat.Matches(q, r) {
			return r
		}
		// After a lost reply, a refusal cannot rule out an earlier write.
		if r.OK && r.Rev <= rev || !r.OK && (!first || r.Reject.Code == "OUTCOME_UNKNOWN") {
			return r
		}
		switch {
		case r.Replayed:
			*outcome = replayProof
		case r.OK:
			*outcome = freshWrite
		default:
			code := r.Reject.Code
			*outcome = otherRefusal
			if code == "ILLEGAL" || strings.HasPrefix(code, "ILLEGAL_") {
				*outcome = illegalWrite
			}
		}
		return r
	}
}

// Seed one unseen leaf in disposable shell memory. The scripted handler
// independently checks the exact packet on every retry, including recovery.
type writeFixture struct {
	t       *testing.T
	dir     string
	prompt  wire.Prompt
	level   string
	preview wire.Response
	replies []wire.Response
	packet  []byte
	sends   int
}

func newWriteFixture(t *testing.T, kind string) *writeFixture {
	p := wire.Prompt{ID: "choice", Ver: 1, Seat: "A", Join: "any", Tags: []string{"operational"}, RuleRef: wire.Refs{"TEST:rules#1"}}
	a := wire.Action{Kind: kind, Path: wire.Path{{Name: "kind", IDs: []string{kind}}}}
	c := ShellConfig{Match: "m1", Seat: p.Seat, Dir: t.TempDir()}
	s := shell{cfg: c, mem: memory{Match: c.Match, Seat: c.Seat, Options: []offered{{Prompt: p, Action: a}}}}
	if !s.save() {
		t.Fatal("could not seed the synthetic menu")
	}
	return &writeFixture{t: t, dir: c.Dir, prompt: p, level: "L0",
		preview: wire.Response{V: wire.Version, OK: true, Rev: 1, Data: wire.PreviewData{}}}
}

func (f *writeFixture) call(_ context.Context, q wire.Request) wire.Response {
	r := wire.Response{V: wire.Version, OK: true, Rev: 1}
	switch q.Cmd {
	case "view":
		if f.sends > 0 {
			return wire.Failure("PROVIDER_FAULT") // refresh fails after a receipt
		}
		r.Data = wire.ViewData{Privacy: "uncertified", View: wire.View{Prompts: []wire.Prompt{f.prompt}}}
	case "table":
		r.Data = wire.StatusData{Delegated: true, Policy: wire.Policy{Enabled: true, Level: f.level}}
	case "preview":
		return f.preview
	case "commit", "draft":
		packet, err := wire.Canonical(q)
		if err != nil || !wire.ValidCommandID(q.CommandID) || f.sends >= len(f.replies) {
			f.t.Fatal("unexpected write")
		}
		if f.sends == 0 {
			f.packet = packet
		} else if !bytes.Equal(f.packet, packet) {
			f.t.Fatal("retry changed the packet")
		}
		r = f.replies[f.sends]
		f.sends++
		if r.Receipt != nil && r.Receipt.CommandID == "" {
			receipt := *r.Receipt
			receipt.CommandID = q.CommandID
			r.Receipt = &receipt
		}
	default:
		f.t.Fatal("unexpected read")
	}
	return r
}

func (f *writeFixture) do(want writeOutcome, sends, exit int, contains string) string {
	f.t.Helper()
	var got writeOutcome
	out, code := ask(f.t, observeWrite(f.call, &got), "A", f.dir, 0, "do", "1")
	if got != want || f.sends != sends || code != exit {
		f.t.Fatalf("got disposition %q, sends %d, exit %d; want %q, %d, %d", got, f.sends, code, want, sends, exit)
	}
	if !strings.Contains(out, contains) {
		f.t.Fatal("missing expected shell text")
	}
	return out
}

func TestShellWriteRefusal(t *testing.T) {
	illegal := wire.Response{V: wire.Version, Reject: &wire.Reject{Code: "ILLEGAL_ACTION", RuleRef: wire.Refs{"TEST:rules#1"}}}
	var baseline string
	for sends, want := range []writeOutcome{noNewWrite, illegalWrite} {
		plain, wrapped := newWriteFixture(t, "move"), newWriteFixture(t, "move")
		if sends == 0 {
			plain.preview, wrapped.preview = illegal, illegal
		} else {
			plain.replies = []wire.Response{illegal}
			wrapped.replies = plain.replies
		}
		out, code := ask(t, plain.call, "A", plain.dir, 0, "do", "1")
		if sends == 0 {
			baseline = out
		}
		observed := wrapped.do(want, sends, wire.ExitRejected, "ILLEGAL_ACTION ")
		if code != wire.ExitRejected || plain.sends != sends || out != baseline || observed != baseline {
			t.Fatal("expected identical refusal bytes with and without observation in both phases")
		}
	}
}

func TestShellWriteOutcome(t *testing.T) {
	hash, err := wire.Digest(wire.View{})
	if err != nil {
		t.Fatal("cannot digest synthetic view")
	}
	receipt := func(rev int64, replay bool, id string) wire.Response {
		event := wire.VisibleEvent{Kind: "changed", Source: "engine", RuleRef: wire.Refs{"TEST:rules#1"}}
		return wire.Response{V: wire.Version, OK: true, Rev: rev, Replayed: replay,
			Data:    wire.WriteData{Events: []wire.StreamEvent{{EventID: 1, Rev: rev, Event: event}}},
			Receipt: &wire.CommitReceipt{CommandID: id, Rev: rev, Events: [2]int64{1, 1}, ViewHash: hash}}
	}
	fresh, replay := receipt(2, false, ""), receipt(2, true, "")
	lost := wire.Failure("OUTCOME_UNKNOWN")
	illegal := wire.Response{V: wire.Version, Reject: &wire.Reject{Code: "ILLEGAL", RuleRef: wire.Refs{"TEST:rules#1"}}}
	repeated := illegal
	repeated.Replayed = true
	for _, tc := range []struct {
		name    string
		replies []wire.Response
		want    writeOutcome
		text    string
	}{
		{"receipt then failed view", []wire.Response{fresh}, freshWrite, "done: move | receipt "},
		{"lost then replay", []wire.Response{lost, replay}, replayProof, "already done: move | receipt "},
		{"lost then fresh", []wire.Response{lost, fresh}, freshWrite, "done: move | receipt "},
		{"lost then illegal", []wire.Response{lost, illegal}, unresolvedWrite, "OUTCOME_UNKNOWN "},
		{"replayed refusal", []wire.Response{repeated}, replayProof, "ILLEGAL "},
		{"wrong receipt", []wire.Response{receipt(2, false, "other_command_id"), illegal}, unresolvedWrite, "OUTCOME_UNKNOWN "},
		{"old revision", []wire.Response{receipt(1, false, ""), lost}, unresolvedWrite, "OUTCOME_UNKNOWN "},
		{"stale write", []wire.Response{wire.Failure("STALE_BASIS")}, otherRefusal, "STALE_BASIS "},
		{"policy at write", []wire.Response{wire.Failure("ORDER_BLOCKED")}, otherRefusal, "ORDER_BLOCKED "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWriteFixture(t, "move")
			f.replies = tc.replies
			out := f.do(tc.want, len(tc.replies), wire.ExitRejected, tc.text)
			if tc.replies[len(tc.replies)-1].OK && !strings.Contains(out, "\nPROVIDER_FAULT ") {
				t.Fatal("missing failed refresh after receipt")
			}
		})
	}
	t.Run("pending across shells", func(t *testing.T) {
		f := newWriteFixture(t, "move")
		f.replies = []wire.Response{lost, lost, illegal, fresh}
		f.do(unresolvedWrite, 2, wire.ExitRejected, "OUTCOME_UNKNOWN ")
		f.do(noNewWrite, 3, wire.ExitRejected, "OUTCOME_UNKNOWN ")
		f.do(noNewWrite, 4, wire.ExitRejected, "done: move | receipt ")
	})
	t.Run("draft", func(t *testing.T) {
		f := newWriteFixture(t, "draft.seal")
		f.replies = []wire.Response{illegal}
		f.do(illegalWrite, 1, wire.ExitRejected, "ILLEGAL ")
	})
}

func TestShellWriteNotSent(t *testing.T) {
	stale := newWriteFixture(t, "move")
	stale.prompt.Ver++
	stale.do(noNewWrite, 0, wire.ExitRejected, "STALE_BASIS ")
	reserved := newWriteFixture(t, "move")
	reserved.level = "L2"
	reserved.do(noNewWrite, 0, wire.ExitRejected, "CONFIRM_REQUIRED ")
	confirm := newWriteFixture(t, "move")
	confirm.preview.Data = wire.PreviewData{Irreversible: true}
	confirm.do(noNewWrite, 0, wire.ExitOK, "Not written.")
}
