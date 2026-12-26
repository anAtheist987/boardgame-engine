package client

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/seat"
	"bge.invalid/engine/unstable/transport"
)

// Batch runs one explicit CLI request and its bounded prerequisites on a
// single grant. Only the CLI collects replies. Each exchange is ordinary v1.
func Batch(ctx context.Context, request wire.Request, out io.Writer) (exit int) {
	conn, err := seat.Dial(ctx)
	if errors.Is(err, transport.ErrBinding) {
		return Write(out, wire.Failure("NOT_YOURS"), false)
	}
	if err != nil {
		return Write(out, wire.Failure("INTERNAL"), false)
	}
	defer conn.Close()
	return batch(ctx, request, out, conn.Do)
}

type expansion struct {
	View   wire.Response  `json:"view"`
	Expand *wire.Response `json:"expand"`
}

type submission struct {
	View    wire.Response  `json:"view"`
	Preview *wire.Response `json:"preview"`
	Commit  *wire.Response `json:"commit"`
}

func batch(ctx context.Context, req wire.Request, out io.Writer, call seat.Handler) (exit int) {
	failure := "INTERNAL"
	defer func() {
		if recover() != nil {
			exit = Write(out, wire.Failure(failure), false)
		}
	}()
	write := func(result any, code int) int {
		packet, err := wire.Canonical(result)
		if err != nil {
			return Write(out, wire.Failure(failure), false)
		}
		return writeResult(out, append(packet, '\n'), code)
	}
	s := session{ctx: ctx, match: req.Match, seat: req.Seat, call: call}
	view := s.exchange(s.request("view"))
	d, ok := view.Data.(wire.ViewData)
	if req.Cmd == "view" {
		result := expansion{View: view}
		if !view.OK || !ok || len(d.View.Prompts) != 1 {
			return write(result, view.ExitCode())
		}
		p := d.View.Prompts[0]
		if len(view.Now.Yours) > 0 && !slices.Equal(view.Now.Yours, []string{p.ID}) {
			return write(result, wire.ExitInternal)
		}
		q := s.request("expand")
		q.Basis, q.Path = basis(p), wire.Path{}
		s.rev = view.Rev
		reply := s.exchange(q)
		result.Expand = &reply
		return write(result, reply.ExitCode())
	}
	if req.Cmd != "commit" || req.Action == nil {
		return Write(out, wire.Failure("USAGE"), false)
	}
	result := submission{View: view}
	if !view.OK || !ok {
		return write(result, view.ExitCode())
	}

	// Ask the host about the exact caller-supplied basis, even when stale.
	// A local prompt must never silently replace it.
	q := s.request("preview")
	q.Basis, q.Action = req.Basis, req.Action
	s.rev = view.Rev
	preview := s.exchange(q)
	result.Preview = &preview
	if !preview.OK {
		return write(result, preview.ExitCode())
	}
	prefix := preview.Data.(wire.PreviewData)
	if d.Privacy != "certified" || prefix.Irreversible || prefix.Stop != nil ||
		reservedChoice(req.Action.Kind) || !sameDecision(req.Basis, view, preview) {
		return write(result, wire.ExitRejected)
	}
	if ctx.Err() != nil {
		return write(result, wire.ExitInternal)
	}

	// No reparse, rebind, second choice, or retry. Only the original packet
	// can reach the ordinary host's admission and durable receipt checks.
	failure = "OUTCOME_UNKNOWN"
	commit := s.exchange(req)
	result.Commit = &commit
	return write(result, commit.ExitCode())
}

func sameDecision(want string, view, preview wire.Response) bool {
	if terminal(view) || preview.Rev != view.Rev ||
		!slices.Equal(preview.Now.Where, view.Now.Where) ||
		!slices.Equal(preview.Now.Yours, view.Now.Yours) ||
		!slices.Equal(preview.Now.WaitingOn, view.Now.WaitingOn) {
		return false
	}
	for _, p := range view.Data.(wire.ViewData).View.Prompts {
		if basis(p) == want {
			return len(view.Now.Yours) == 0 || slices.Contains(view.Now.Yours, p.ID)
		}
	}
	return false
}

// Exclude protocol controls and explicit boundary names even when a caller
// presents them as ordinary actions. The server still judges every action.
func reservedChoice(kind string) bool {
	for _, word := range strings.FieldsFunc(strings.ToLower(kind), func(r rune) bool {
		return r == '.' || r == '_' || r == ':' || r == '-'
	}) {
		switch word {
		case "undo", "amend", "draft", "seal", "deal", "negotiate", "negotiation",
			"speech", "speak", "send", "table", "ctl", "random", "hidden":
			return true
		}
	}
	return false
}
