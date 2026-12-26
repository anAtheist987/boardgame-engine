//go:build bge_test

// Command smoke exercises a real local stream with a disposable upstream.
package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"time"

	"bge.invalid/engine/seat/launcher"
	"bge.invalid/engine/unstable/host/testrelay"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/kernel/wire"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var ok bool
	switch {
	case len(os.Args) == 1:
		ok = smoke(ctx, "")
	case len(os.Args) == 3 && os.Args[1] == "-bge" && os.Args[2] != "":
		ok = smoke(ctx, os.Args[2])
	case len(os.Args) == 2 && os.Args[1] == "serve":
		ok = serve(ctx)
	default:
		fmt.Fprintln(os.Stderr, "usage: smoke [serve | -bge PATH]")
		os.Exit(5)
	}
	if !ok {
		fmt.Fprintln(os.Stderr, "testrelay fixture failed")
		os.Exit(1)
	}
}

// This double has no game, state or grant selector. Only the transport
// diagnostic succeeds. Every authorized game call is unsupported.
func fixture(_ context.Context, req wire.Request) wire.Response {
	if req.Cmd == "doctor" && req.Game == "" {
		return wire.Response{V: wire.Version, OK: true,
			Now:  wire.Now{Yours: []string{}, WaitingOn: []string{}, Where: []string{}},
			Next: []string{}, Data: wire.DoctorData{Version: "testrelay", Checks: []wire.Check{}}}
	}
	return wire.Failure("UNSUPPORTED")
}

func serve(ctx context.Context) bool {
	r, err := testrelay.Start(ctx, "m1", "A", fixture)
	if err != nil {
		return false
	}
	fmt.Println(r.Endpoint())
	<-r.Done()
	return r.Close() == nil
}

func smoke(parent context.Context, path string) bool {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	grant, revoke := context.WithCancel(ctx)
	defer revoke()
	var calls atomic.Int32
	parked := make(chan struct{}, 1)
	r, err := testrelay.Start(grant, "m1", "A", func(ctx context.Context, req wire.Request) wire.Response {
		calls.Add(1)
		if req.Cmd == "wait" {
			parked <- struct{}{}
			<-ctx.Done()
		}
		return fixture(ctx, req)
	})
	if err != nil {
		return false
	}
	defer r.Close()
	c, err := transport.Dial(ctx, r.Endpoint())
	if err != nil {
		return false
	}
	defer c.Close()
	view := wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"}
	foreign, other := view, view
	foreign.Seat, other.Match = "B", "m2"
	create := wire.Request{V: 1, Cmd: "new", Match: "m1", Seat: "A", Game: "fixture",
		CommandID: "fixture_new_0001", Config: &wire.Config{Scenario: "empty", Seats: []string{"A"}, Variants: wire.Fields{}}}
	send := wire.Request{V: 1, Cmd: "table", Match: "m1", Seat: "A", Op: "send",
		CommandID: "fixture_send_001", Channel: "c", Window: "w", Text: "discard"}
	activity := wire.Request{V: 1, Cmd: "table", Match: "m1", Seat: "A", Op: "activity",
		CommandID: "fixture_touch_01", Input: "touch"}
	for _, p := range []struct {
		req       wire.Request
		code      string
		forwarded int32
	}{
		{create, "UNSUPPORTED", 1},
		{view, "UNSUPPORTED", 1},
		{foreign, "NOT_YOURS", 0},
		{other, "NOT_YOURS", 0},
		{send, "NOT_YOURS", 0},
		{activity, "NOT_YOURS", 0},
		{wire.Request{V: 1, Cmd: "doctor"}, "", 1},
	} {
		before := calls.Load()
		reply := c.Call(ctx, p.req)
		if !matches(reply, p.code) || calls.Load()-before != p.forwarded {
			return false
		}
		if path != "" {
			if !cli(grant, path, r.Endpoint(), p.req, p.code) || calls.Load()-before != 2*p.forwarded {
				return false
			}
		}
	}
	fmt.Printf("fixture (external bge=%t): new/view UNSUPPORTED, foreign seat/match and send/activity NOT_YOURS, doctor OK\n", path != "")

	// Revoke during dispatch. No late fixture reply, stream reuse or redial.
	result := make(chan wire.Response, 1)
	go func() {
		result <- c.Call(ctx, wire.Request{V: 1, Cmd: "wait", Match: "m1", Seat: "A", Timeout: 60000})
	}()
	select {
	case <-parked:
	case <-ctx.Done():
		return false
	}
	revoke()
	<-r.Done()
	reply := <-result
	if r.Close() != nil || !(matches(reply, "INTERNAL") || matches(reply, "NOT_YOURS")) ||
		!matches(c.Call(ctx, view), "INTERNAL") {
		return false
	}
	if stale, err := transport.Dial(ctx, r.Endpoint()); err == nil {
		stale.Close()
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	fmt.Println("fixture: wait cancelled, stream closed, old endpoint unavailable")
	return delegate(ctx, create, view)
}

func delegate(ctx context.Context, create, view wire.Request) bool {
	revoked := make(chan struct{})
	expires, _ := ctx.Deadline()
	binding := launcher.Binding{
		Match: "m1", Seat: "A", Role: launcher.Delegate, Revoked: revoked, Expires: expires,
	}
	r, err := testrelay.StartBound(ctx, binding, fixture)
	if err != nil {
		return false
	}
	defer r.Close()
	c, err := transport.Dial(ctx, r.Endpoint())
	if err != nil {
		return false
	}
	defer c.Close()
	if !matches(c.Call(ctx, create), "NOT_YOURS") || !matches(c.Call(ctx, view), "UNSUPPORTED") {
		return false
	}
	close(revoked)
	<-r.Done()
	if r.Close() != nil || !matches(c.Call(ctx, view), "INTERNAL") || ctx.Err() != nil {
		return false
	}
	if stale, err := testrelay.StartBound(ctx, binding, fixture); err == nil {
		stale.Close()
		return false
	}
	fmt.Println("fixture: delegate creation denied, revoked binding retired and refused")
	return true
}

func matches(reply wire.Response, code string) bool {
	if code == "" {
		d, ok := reply.Data.(wire.DoctorData)
		return reply.OK && ok && d.Version == "testrelay"
	}
	got, err := wire.Canonical(reply)
	want, wantErr := wire.Canonical(wire.Failure(code))
	return err == nil && wantErr == nil && bytes.Equal(got, want)
}

// Only the operator chooses the executable. No shell, inherited binding,
// ambient credentials, request text in argv or child diagnostics in logs.
func cli(ctx context.Context, path, endpoint string, req wire.Request, code string) bool {
	exe, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	dir, err := os.MkdirTemp("", "testrelay-")
	if err != nil {
		return false
	}
	defer os.Remove(dir)
	packet, err := wire.Canonical(req)
	if err != nil {
		return false
	}
	cmd := exec.CommandContext(ctx, exe, req.Cmd, "--json-stdin")
	cmd.Dir, cmd.Env = dir, []string{"BGE_ENDPOINT=" + endpoint}
	cmd.Stdin = bytes.NewReader(append(packet, '\n'))
	var out, diag bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diag
	err = cmd.Run()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != wire.ExitCode(code) ||
		(err != nil && code == "") || diag.Len() != 0 || bytes.Count(out.Bytes(), []byte{'\n'}) != 1 ||
		bytes.Contains(out.Bytes(), []byte{'\r'}) || !bytes.HasSuffix(out.Bytes(), []byte{'\n'}) {
		return false
	}
	reply, err := wire.DecodeResponse(out.Bytes())
	return err == nil && matches(reply, code)
}
