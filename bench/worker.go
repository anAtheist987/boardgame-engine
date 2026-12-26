package bench

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"time"

	"bge.invalid/engine/bench/phase"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/transport"
)

type sample struct {
	PID, ClientPID int
	Start          int64
	Reply, Prime   []byte
	NS, Service    int64
}

// launch ends the timer at the response LF, before waiting for clean exit.
func launch(exe, dir, mode, store, endpoint string, q wire.Request) sample {
	b, err := wire.Canonical(q)
	check(err)
	timeout, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	c := exec.CommandContext(timeout, exe, mode, store, q.Cmd)
	hide(c)
	c.Dir = dir
	c.Env = append(os.Environ(), "BGE_ENDPOINT="+endpoint, "BGE_TEST_CACHE_MODE=", "BGE_TEST_CACHE_REPORT=1")
	c.Stdin = bytes.NewReader(b)
	c.Stderr = os.Stderr
	pipe, err := c.StdoutPipe()
	check(err)
	rd := bufio.NewReader(pipe)
	wall := time.Now().UnixNano()
	start := phase.Now()
	check(c.Start())
	line, e := rd.ReadBytes('\n')
	ns := phase.Now() - start
	rest, readErr := io.ReadAll(rd)
	check(c.Wait())
	check(e)
	check(readErr)
	require(len(rest) == 0, "unexpected output")
	if mode == "cold" || mode == "cli" {
		return sample{Reply: line, NS: ns, Start: wall, PID: c.Process.Pid}
	}
	var v sample
	check(json.Unmarshal(line, &v))
	v.ClientPID, v.PID = v.PID, c.Process.Pid
	return v
}

// One serial request stream. Start at entry to the parsed handler. The first
// Write receives the serialized response including LF, before socket I/O.
type meter struct {
	net.Listener
	start int64
	sent  chan sample
}
type observed struct {
	net.Conn
	m *meter
}

func (m *meter) Accept() (net.Conn, error) {
	c, e := m.Listener.Accept()
	if e != nil {
		return nil, e
	}
	return observed{c, m}, nil
}
func (c observed) Write(b []byte) (int, error) {
	elapsed := phase.Now() - c.m.start
	n, err := c.Conn.Write(b)
	c.m.sent <- sample{Reply: bytes.Clone(b), Service: elapsed}
	return n, err
}
func warm(cat Catalog, store, mode string, q wire.Request) {
	s, e := host.Open(ctx, store, cat()...)
	check(e)
	h := grant(s, q)
	ln, e := transport.Listen("")
	check(e)
	m := &meter{Listener: ln, sent: make(chan sample, 1)}
	serve, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- transport.Serve(serve, m, func(c context.Context, r wire.Request) wire.Response {
			m.start = phase.Now()
			return h(c, r)
		})
	}()
	ep := ln.Addr().String()
	c, err := transport.Dial(ctx, ep)
	check(err)
	// Prime recovery and exercise the same connection before starting the timer.
	call := func(r wire.Request) sample {
		start := phase.Now()
		out := c.Call(ctx, r)
		ns := phase.Now() - start
		success(r, out)
		v := <-m.sent
		v.NS = ns
		raw, e := wire.Canonical(out)
		check(e)
		equal(v.Reply, append(raw, '\n'))
		return v
	}
	prime := call(wire.Request{V: 1, Match: q.Match, Seat: q.Seat, Cmd: "view"})
	var v sample
	phase.Times.Read = 0
	if mode == "persistent" {
		v = call(q)
	} else {
		exe, err := os.Executable()
		check(err)
		v = launch(exe, "", "cli", "-", ep, q)
		sent := <-m.sent
		v.Service = sent.Service
		equal(sent.Reply, v.Reply)
	}
	v.Prime = prime.Reply
	check(c.Close())
	cancel()
	check(<-done)
	check(s.Close())
	saveTimes()
	check(json.NewEncoder(os.Stdout).Encode(v))
}

func equal(a, b []byte) { require(len(a) > 0 && bytes.Equal(a, b), "reply drift: run void") }
