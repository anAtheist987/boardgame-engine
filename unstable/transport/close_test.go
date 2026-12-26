//go:build go1.25

package transport

import (
	"context"
	"net"
	"testing"
	"testing/synctest"
)

// Model an OS close that wakes Accept or Read before cleanup has finished.
// A second Close need not wait for the first one.
type delayedClose struct {
	started chan struct{}
	release chan struct{}
}

func (d delayedClose) Close() error {
	select {
	case <-d.started:
		return net.ErrClosed
	default:
		close(d.started)
		<-d.release
		return nil
	}
}

func (d delayedClose) Accept() (net.Conn, error) {
	<-d.started
	return nil, net.ErrClosed
}

func (d delayedClose) Addr() net.Addr { return nil }

type delayedConn struct {
	net.Conn
	delay delayedClose
}

func (c delayedConn) Close() error { return c.delay.Close() }
func (c delayedConn) Read([]byte) (int, error) {
	<-c.delay.started
	return 0, net.ErrClosed
}

func TestShutdownJoinsClose(t *testing.T) {
	for _, name := range []string{"listener", "stream"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				d := delayedClose{make(chan struct{}), make(chan struct{})}
				done := make(chan error, 1)
				go func() {
					if name == "stream" {
						done <- ServeConn(ctx, delayedConn{delay: d}, nil)
					} else {
						done <- Serve(ctx, d, nil)
					}
				}()
				synctest.Wait() // blocked in Accept or Read
				cancel()
				<-d.started
				synctest.Wait() // the server can now only be waiting for Close
				if len(done) != 0 {
					t.Error("returned before Close finished")
				}
				close(d.release)
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}
