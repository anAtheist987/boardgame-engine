//go:build bge_test

package invariants

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/wire"
)

type input struct {
	Point      string
	Seed       uint64
	New, Write wire.Request
}

func dispatch(s *host.Server, r wire.Request) wire.Response {
	grant, code := s.Grant(table.Binding{Match: r.Match, Seat: r.Seat, Role: table.Principal, Create: r.Cmd == "new"}, time.Minute)
	if code != "" {
		return wire.Failure(code)
	}
	defer s.Revoke(grant)
	return s.Handler(grant)(context.Background(), r)
}

// Child must run in a new disposable directory. Refuse an existing store.
// Only the storage hook can produce the expected process exit of 86.
func Child(a gate.Adapter) {
	var in input
	if json.NewDecoder(os.Stdin).Decode(&in) != nil || !host.TestValidCrashPoint(in.Point) || os.Mkdir("store", 0700) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f, err := a.Factory()
	if err != nil {
		return
	}
	s, err := host.Open(ctx, "store", f)
	if err != nil {
		return
	}
	defer s.Close()
	seed := play.Seed(in.Seed)
	s.TestSetup(&seed, "")
	if !dispatch(s, in.New).OK || s.TestCrashAt(in.New.Match, in.Point) != nil {
		return
	}
	dispatch(s, in.Write)
}
func recovery(a gate.Adapter, n uint64, writes []play.Event, prefix []string) []evidence.Row {
	var rows []evidence.Row
	for _, point := range []string{"append", "synced", "checkpoint"} {
		rows = append(rows, probe(a, input{point, n, writes[0].Request, writes[1].Request}, writes[1], prefix))
	}
	return rows
}
func probe(a gate.Adapter, in input, want play.Event, prefix []string) evidence.Row {
	row := evidence.Row{Kind: "crash", Label: in.Point, Exit: -1, Seq: want.Step.Seq}
	dir, err := os.MkdirTemp("", "gate-recovery-")
	if err != nil {
		return row
	}
	defer os.RemoveAll(dir)
	self, err := os.Executable()
	if err != nil {
		return row
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, append(prefix, "crash-child", in.New.Game)...)
	play.Hidden(cmd)
	b, err := json.Marshal(in)
	if err != nil {
		return row
	}
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(b)
	_ = cmd.Run()
	if cmd.ProcessState == nil {
		return row
	}
	row.Exit = cmd.ProcessState.ExitCode()
	if row.Exit != 86 {
		return row
	}
	store := filepath.Join(dir, "store")
	reopen := func() (*host.Server, error) {
		f, err := a.Factory()
		if err != nil {
			return nil, err
		}
		return host.Open(ctx, store, f)
	}
	srv, err := reopen()
	if err != nil {
		return row
	}
	got := dispatch(srv, in.Write)
	if srv.Close() != nil {
		return row
	}
	row.Reply = string(mustPacket(got))
	row.Request = string(mustPacket(in.Write))
	row.A = want.Step.StateHash
	// Force a second cold reopen even when retry repaired a partial append.
	srv, err = reopen()
	if err != nil {
		return row
	}
	defer srv.Close()
	d, err := srv.TestDigest(in.New.Match)
	if err == nil && d.Seq == row.Seq {
		row.B = d.StateHash
	}
	return row
}
func mustPacket(v any) []byte { b, _ := wire.Canonical(v); return b }
