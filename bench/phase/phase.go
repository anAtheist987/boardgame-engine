// Package phase is a serial stopwatch for the optional single-call cold
// overlay. Never import it in ordinary engine or measured subject code.
package phase

import (
	"encoding/json"
	"os"
	"time"
)

type Mark struct {
	At   int64
	Name string
}

var (
	marks       = make([]Mark, 0, 256)
	origin      time.Time
	name, group string
)

func Next(s string) {
	t := time.Now()
	if origin.IsZero() {
		origin = t
	}
	name = s
	marks = append(marks, Mark{origin.UnixNano() + t.Sub(origin).Nanoseconds(), s})
}

// Enter restores the current interval on return. Helpers called inside
// an inspection (e.g. provider decode) therefore never get double charged.
func Enter(s string) func() {
	last := name
	Next(group + s)
	return func() { Next(last) }
}
func Scope(s string) func() {
	last := group
	group = s + "."
	done := Enter("other")
	return func() { done(); group = last }
}
func Save() {
	b, e := json.Marshal(marks)
	if e != nil || os.WriteFile("phases.json", b, 0600) != nil {
		panic("trace unavailable")
	}
}
