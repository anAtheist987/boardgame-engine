package seat_test

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bge.invalid/engine/seat"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/wire"
)

func ExampleDial() {
	ctx := context.Background()
	c, err := seat.Dial(ctx)
	if err != nil {
		return
	}
	defer c.Close()
	for _, cmd := range []string{"view", "log"} {
		reply := c.Do(ctx, wire.Request{V: 1, Cmd: cmd, Match: "m1", Seat: "A"})
		if !reply.OK {
			return
		}
		fmt.Println(reply.Rev)
	}
}

type counted struct {
	net.Listener
	accepts atomic.Int32
}

func (l *counted) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.accepts.Add(1)
	}
	return c, err
}

func listen(t *testing.T) *counted {
	t.Helper()
	ln, err := transport.Listen("")
	if err != nil {
		t.Fatal(err)
	}
	l := &counted{Listener: ln}
	t.Cleanup(func() { l.Close() })
	t.Chdir(t.TempDir())
	t.Setenv("BGE_ENDPOINT", ln.Addr().String())
	return l
}

func serve(t *testing.T, l *counted, h seat.Handler) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- transport.Serve(ctx, l, h) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

func view() wire.Request { return wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"} }

func TestPersistentConnection(t *testing.T) {
	l := listen(t)
	if runtime.GOOS == "windows" && l.Addr().Network() != "npipe" {
		t.Fatal("expected named pipe")
	}
	var calls atomic.Int32
	serve(t, l, func(_ context.Context, r wire.Request) wire.Response {
		calls.Add(1)
		if r.Cmd != "view" {
			t.Errorf("extra protocol frame %q", r.Cmd)
		}
		return wire.Failure("NOT_YOURS")
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	check := func(r wire.Response) {
		if r.Reject == nil || r.Reject.Code != "NOT_YOURS" {
			t.Errorf("unexpected reply %v", r)
		}
	}
	const n = 8
	for range n {
		check(seat.RoundTrip(ctx, view()))
	}
	if l.accepts.Load() != n || calls.Load() != n {
		t.Fatal("one-shot count", l.accepts.Load(), calls.Load())
	}
	t.Logf("%s one-shot: %d accepts, %d requests", l.Addr().Network(), l.accepts.Load(), calls.Load())
	c, err := seat.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	t.Setenv("BGE_ENDPOINT", "invalid")
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() { defer wg.Done(); check(c.Do(ctx, view())) }()
	}
	wg.Wait()
	t.Logf("%s persistent: %d accepts, %d requests", l.Addr().Network(), l.accepts.Load()-n, calls.Load()-n)
	if l.accepts.Load() != n+1 || calls.Load() != 2*n {
		t.Fatal("unexpected persistent count")
	}
}

func TestBinding(t *testing.T) {
	l := listen(t)
	ctx := t.Context()
	file := func(addr string) {
		t.Helper()
		if err := os.WriteFile(".bge-seat", []byte(addr+"\r\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	deny := func() {
		t.Helper()
		if c, err := seat.Dial(ctx); err == nil {
			c.Close()
			t.Fatal("invalid binding")
		}
		if r := seat.RoundTrip(ctx, view()); r.ExitCode() != wire.ExitNotYours {
			t.Fatal(r)
		}
	}
	file(l.Addr().String() + "-other")
	deny()
	file(l.Addr().String())
	if _, err := seat.ResolveEndpoint(); err != nil {
		t.Fatal(err)
	}
	if err := os.Unsetenv("BGE_ENDPOINT"); err != nil {
		t.Fatal(err)
	}
	serve(t, l, func(context.Context, wire.Request) wire.Response { return wire.Failure("UNSUPPORTED") })
	if r := seat.RoundTrip(ctx, view()); r.Reject == nil || r.Reject.Code != "UNSUPPORTED" {
		t.Fatal(r)
	}
	if err := os.Mkdir("child", 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir("child")
	deny()
	if l.accepts.Load() != 1 {
		t.Fatal("binding fallback")
	}
}

func TestLostWrite(t *testing.T) {
	for _, mode := range []string{"drop", "cancel", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			l := listen(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			call, interrupt := context.WithCancel(ctx)
			defer interrupt()
			received := make(chan string, 1)
			go func() {
				c, err := l.Accept()
				if err != nil {
					received <- ""
					return
				}
				defer c.Close()
				// Observe any redial as well as the original write. Close
				// additional streams immediately so a retry cannot hang.
				go func() {
					for {
						extra, err := l.Accept()
						if err != nil {
							return
						}
						extra.Close()
					}
				}()
				in := bufio.NewReader(c)
				frame, err := in.ReadBytes('\n')
				req, e := wire.DecodeRequest(frame)
				if err != nil || e != nil {
					received <- ""
					return
				}
				received <- req.CommandID
				switch mode {
				case "cancel":
					interrupt()
					_, _ = in.ReadByte()
				case "mismatch":
					r := wire.Failure("INTERNAL")
					r.OK, r.Reject, r.Data = true, nil, wire.DoctorData{Version: "v1", Checks: []wire.Check{}}
					b, _ := wire.Canonical(r)
					_, _ = c.Write(append(b, '\n'))
				}
			}()
			c, err := seat.Dial(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			req := wire.Request{V: 1, Cmd: "new", Game: "DEMO", Match: "m1", Seat: "A", CommandID: "create_match_001",
				Config: &wire.Config{Scenario: "single", Seats: []string{"A"}, Variants: wire.Fields{}}}
			r := c.Do(call, req)
			if r.Reject == nil || r.Reject.Code != "OUTCOME_UNKNOWN" {
				t.Fatal(r)
			}
			if id := <-received; id != req.CommandID {
				t.Fatal("write did not reach peer")
			}
			if r := c.Do(ctx, view()); r.Reject == nil || r.Reject.Code != "INTERNAL" {
				t.Fatal("broken connection reused", r)
			}
			if l.accepts.Load() != 1 || ctx.Err() != nil {
				t.Fatal("redial or timeout")
			}
		})
	}
}
