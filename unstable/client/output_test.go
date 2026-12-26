package client

import (
	"bytes"
	"context"
	"io"
	"slices"
	"testing"
	"time"

	"bge.invalid/engine/lookup"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/wire"
)

func TestSendPinsWhyAndRule(t *testing.T) {
	t.Chdir(t.TempDir())
	ln, err := transport.Listen("")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BGE_ENDPOINT", ln.Addr().String())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	book, err := lookup.Open(plugin.Catalog{}, "", "DEMO", "demo-index-v1")
	if err != nil {
		t.Fatal(err)
	}
	rule, reject := book.Rule(demoRef)
	if reject != nil {
		t.Fatal(reject)
	}
	var calls []string
	done := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		// Even a redial to the original address must fail.
		ln.Close()
		if err != nil {
			done <- err
			return
		}
		done <- transport.ServeConn(ctx, c, func(_ context.Context, q wire.Request) wire.Response {
			calls = append(calls, q.Cmd)
			switch q.Cmd {
			case "why":
				return success(2, wire.WhyData{RuleRef: wire.Refs{demoRef}})
			case "log":
				if q.Match != "m1" || q.Seat != "A" || q.After == nil || *q.After != 1 || q.Limit != 1 {
					t.Errorf("wrong projected log query: %+v", q)
				}
				return success(2, wire.LogData{After: 1})
			case "rule":
				if q.Game == "DEMO" && q.Ref == demoRef {
					return success(0, rule)
				}
			}
			return wire.Failure("UNSUPPORTED")
		})
	}()
	o := Output{Human: true, Plain: true, Lang: "en", Command: "why",
		Request: wire.Request{V: 1, Cmd: "why", Match: "m1", Seat: "A", EventID: 2}}
	var out bytes.Buffer
	exit := o.Send(ctx, &out)
	ln.Close() // also wake Accept if the first dial failed
	if err := <-done; err != nil || exit != 0 || !slices.Equal(calls, []string{"why", "log", "rule"}) {
		t.Fatal(err, exit, calls, out.String())
	}
	containsAll(t, out.String(), "bge rule demo "+demoRef)
	if exit := o.Send(ctx, io.Discard); exit != wire.ExitInternal {
		t.Fatal("stopped relay", exit)
	}
	t.Setenv("BGE_ENDPOINT", "invalid")
	if exit := o.Send(ctx, io.Discard); exit != wire.ExitNotYours {
		t.Fatal("invalid binding", exit)
	}
}
