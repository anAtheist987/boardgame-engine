package exec

import (
	"fmt"

	"bge.invalid/engine/kernel/wire"
)

// Fault is private host evidence. Detail may contain secrets from a provider.
// It must never enter a projection, protocol error, journal or public log.
type Fault struct {
	Method, Seat, Key, Detail string
}

// LastFault returns a copy of the most recent provider fault for an opened
// engine. Read it under the same match lock as Prepare. It is not replayed.
func LastFault(e Engine) (Fault, bool) {
	if source, ok := e.(interface{ lastFault() *Fault }); ok {
		if f := source.lastFault(); f != nil {
			return *f, true
		}
	}
	return Fault{}, false
}

func (e *engine[S]) lastFault() *Fault { return e.fault }

// Keep callback context on the call stack. A nested Emit or Read may fail
// inside Apply. The innermost provider method owns that failure.
type callback struct{ method, seat string }
type cause struct {
	callback
	value any
}

func (at *callback) guard() {
	if v := recover(); v != nil {
		c, ok := v.(cause)
		if !ok {
			c = cause{*at, v}
		}
		if c.seat == "" {
			c.seat = at.seat
		}
		panic(c)
	}
}

// Formatting a provider error may itself panic. Even that must leave the
// fixed public failure intact. Never keep a reference to a provider value.
func detail(v any) (text string) {
	defer func() {
		if recover() != nil || text == "" {
			text = "provider fault without diagnostic text"
		}
	}()
	switch v := v.(type) {
	case denial:
		return "invalid or late rule rejection " + v.code
	case error:
		return v.Error()
	default:
		return fmt.Sprint(v)
	}
}

func (e *engine[S]) record(at callback, key string, v any) {
	if c, ok := v.(cause); ok {
		if c.seat != "" {
			at.seat = c.seat
		}
		at.method, v = c.method, c.value
	}
	e.fault = &Fault{at.method, at.seat, key, detail(v)}
}

func checked(err error) {
	if err != nil {
		panic(err)
	}
}

func (e *engine[S]) allow(ns, kind string, fields wire.Fields) bool {
	defer (&callback{method: "Allow"}).guard()
	if !e.game.Allow(ns, kind, fields) {
		panic("field catalog rejected " + ns + " " + kind)
	}
	return true
}
