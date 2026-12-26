package transport

import (
	"bufio"
	"context"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"bge.invalid/engine/kernel/wire"
)

// Closing the underlying socket wakes Accept before a relay has finished
// cleaning up its private directory. Hold that last step open deliberately.
type drainingListener struct {
	net.Listener
	wake, release chan struct{}
}

func (l *drainingListener) Accept() (net.Conn, error) {
	<-l.wake
	return nil, net.ErrClosed
}

func (l *drainingListener) Close() error {
	close(l.wake)
	<-l.release
	return nil
}

func TestServeDrainsListener(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	l := &drainingListener{wake: make(chan struct{}), release: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, l, nil) }()
	cancel()
	select {
	case <-l.wake:
	case <-time.After(5 * time.Second):
		close(l.release)
		t.Fatal("Close did not start")
	}
	select {
	case <-done:
		close(l.release)
		t.Fatal("returned before listener cleanup")
	case <-time.After(50 * time.Millisecond):
		close(l.release)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not drain")
	}
}

func TestLocalEndpoint(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ln, err := Listen("")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().String()
	if other, err := Listen(addr); err == nil {
		other.Close()
		t.Fatal("listener replaced")
	}
	finished := make(chan error, 1)
	go func() {
		finished <- Serve(ctx, ln, func(_ context.Context, r wire.Request) wire.Response {
			if r.Seat == "A" {
				return wire.Failure("UNSUPPORTED")
			}
			return wire.Failure("NOT_YOURS")
		})
	}()
	t.Chdir(t.TempDir())
	t.Setenv("BGE_ENDPOINT", addr)
	r := wire.Request{V: 1, Cmd: "view", Match: "m", Seat: "A"}
	if res := RoundTrip(ctx, r); res.ExitCode() != 2 {
		t.Fatalf("round trip: %+v", res.Reject)
	}
	if err := os.WriteFile(".bge-seat", []byte(addr+"\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if ep, err := ResolveEndpoint(); err != nil || ep != addr {
		t.Fatal("concurrent agreeing bindings")
	}
	t.Setenv("BGE_ENDPOINT", addr+"2")
	if res := RoundTrip(ctx, r); res.ExitCode() != 4 {
		t.Fatal("conflicting binding")
	}
	c, err := Dial(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			request, exit := r, 2
			if i%2 == 0 {
				request.Seat = "B"
				exit = 4
			}
			if got := c.Call(ctx, request); got.ExitCode() != exit {
				t.Errorf("stream crossed replies: %+v", got.Reject)
			}
		}()
	}
	wg.Wait()
	cancel() // interrupt both Accept and a pending stream read
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("listener did not drain")
	}
}

func TestUnconfirmedWriteRetiresStream(t *testing.T) {
	req := wire.Request{V: 1, Cmd: "table", Op: "revoke", Seat: "A", Match: "m", CommandID: "abcdefghabcdefgh"}
	wrong := wire.Response{V: 1, OK: true, Now: wire.Now{Yours: []string{}, WaitingOn: []string{}, Where: []string{}},
		Next: []string{}, Data: wire.RevokeData{Ack: wire.Ack{CommandID: "abcdefgh12345678"}}}
	body, err := wire.Canonical(wrong)
	if err != nil {
		t.Fatal(err)
	}
	for _, packet := range [][]byte{nil, body, append(body, '\n'), []byte("{bad}\n")} {
		a, b := net.Pipe()
		go func() {
			defer a.Close()
			_, _ = bufio.NewReader(a).ReadBytes('\n')
			if len(packet) > 0 {
				_, _ = a.Write(packet)
			}
		}()
		c := NewClient(b)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		got := c.Call(ctx, req)
		cancel()
		c.Close()
		if got.Reject == nil || got.Reject.Code != "OUTCOME_UNKNOWN" {
			t.Fatalf("unconfirmed: %+v", got.Reject)
		}
	}
}

func TestBadInputAndHandlerPanic(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go ServeConn(ctx, a, func(context.Context, wire.Request) wire.Response { panic("private exception") })
	if _, err := b.Write([]byte("{\"v\":1,\"v\":2}\r\n")); err != nil {
		t.Fatal(err)
	}
	frame, err := bufio.NewReader(b).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	r, err := wire.DecodeResponse(frame)
	if err != nil || r.ExitCode() != 5 {
		t.Fatal("malformed request accepted")
	}
	c := NewClient(b)
	got := c.Call(ctx, wire.Request{V: 1, Cmd: "doctor"})
	if got.Reject == nil || got.Reject.Message != wire.Failure("INTERNAL").Reject.Message {
		t.Fatal("unsafe failure")
	}
}
