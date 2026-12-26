//go:build bge_test

package play

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/wire"
)

// CLI runs the same seeded policy against a disposable tagged host with
// one bound listener per seat and an ordinary CLI process per exchange.
// Check stdout framing and actual exit before handing a reply to the policy.
func CLI(a gate.Adapter, setup int, n uint64, opts Options, binary string) (Result, error) {
	var zero Result
	creator, err := a.Creator(setup)
	if err != nil {
		return zero, err
	}
	bin, err := filepath.Abs(binary)
	if err != nil {
		return zero, err
	}
	dir, err := os.MkdirTemp("", "gate-cli-")
	if err != nil {
		return zero, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	factory, err := a.Factory()
	if err != nil {
		return zero, err
	}
	srv, err := host.Open(ctx, dir, factory)
	if err != nil {
		return zero, err
	}
	defer srv.Close()
	seed := Seed(n)
	srv.TestSetup(&seed, "")
	endpoints := map[string]string{}
	match := "g"
	if a.Script != nil {
		if tape := a.Script(setup); len(tape) > 0 {
			match = tape[0].Match
			creator = tape[0].Seat
		}
	}
	for _, seat := range a.Setups[setup].Seats {
		grant, code := srv.Grant(table.Binding{Match: match, Seat: seat, Role: table.Principal, Create: seat == creator}, time.Hour)
		if code != "" {
			return zero, errors.New("grant")
		}
		ln, err := transport.Listen("")
		if err != nil {
			return zero, err
		}
		endpoints[seat] = ln.Addr().String()
		go transport.Serve(ctx, ln, srv.Handler(grant))
	}
	var failed bool
	opts.Call = func(r wire.Request) wire.Response {
		call, stop := context.WithTimeout(ctx, 15*time.Second)
		defer stop()
		cmd := exec.CommandContext(call, bin, r.Cmd, "--json-stdin")
		Hidden(cmd)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "BGE_ENDPOINT="+endpoints[r.Seat])
		b, _ := wire.Canonical(r)
		cmd.Stdin = bytes.NewReader(append(b, '\n'))
		out, err := cmd.Output()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			failed = true
			return wire.Failure("INTERNAL")
		}
		v, err := wire.DecodeResponse(out)
		raw, _ := wire.Canonical(v)
		if err != nil || !bytes.Equal(out, append(raw, '\n')) || cmd.ProcessState.ExitCode() != v.ExitCode() {
			failed = true
			return wire.Failure("INTERNAL")
		}
		return v
	}
	result := Run(a, setup, n, opts)
	if failed {
		return result, errors.New("cli exchange")
	}
	return result, nil
}
