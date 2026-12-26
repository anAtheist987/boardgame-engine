//go:build bge_test

package paired

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/wire"
)

func TestAuditLogConsistency(t *testing.T) {
	for _, mode := range []string{"strict", "review"} {
		t.Run(mode, func(t *testing.T) {
			a := markedAdapter()
			if mode == "review" {
				a.Game.GateDisclosures = func(wire.Config) []string { return nil }
			}
			c := newObserverControl(t, a)
			u := c.unit
			end := int64(u.Decisions + 1)
			write := slices.IndexFunc(u.Rows, func(r evidence.Row) bool { return r.Kind == "write" && r.Seq == end })
			if write < 0 {
				t.Fatal("missing terminal write")
			}
			q, err := wire.DecodeRequest([]byte(u.Rows[write].Request))
			must(t, err)

			// A nonwriter's final event has neither a writer receipt nor
			// a later prefix. Only a repeated read corroborates its bytes.
			log := slices.IndexFunc(u.Rows, func(r evidence.Row) bool {
				return r.Kind == "pair" && r.Seq == end && r.Seat != q.Seat && strings.Contains(r.Request, `"cmd":"log"`)
			})
			if log < 1 || log+1 >= len(u.Rows) || !strings.Contains(u.Rows[log-1].Request, `"cmd":"wait"`) ||
				!strings.Contains(u.Rows[log+1].Request, `"cmd":"view"`) {
				t.Fatal("missing final observer reads")
			}
			wait, full := u.Rows[log-1], u.Rows[log]
			if !slices.ContainsFunc(u.Rows[:log], func(r evidence.Row) bool {
				return r.Kind == "pair" && r.Seq < end && r.Request == full.Request && r.Reply != full.Reply
			}) {
				t.Fatal("expected a different answer at an earlier sequence")
			}
			v, err := wire.DecodeResponse([]byte(full.Reply))
			must(t, err)
			page := v.Data.(wire.LogData)
			if len(page.Events) < 2 || page.Events[len(page.Events)-1].Event.Kind != "changed" {
				t.Fatal("expected a new terminal projection")
			}
			// A different cursor at the same anchor legitimately returns
			// different bytes. Repeat that scripted-only request as well.
			cursor, err := wire.DecodeRequest([]byte(full.Request))
			must(t, err)
			*cursor.After = 1
			page.Events = page.Events[1:]
			v.Data = page
			suffix := full
			suffix.Request = packetText(t, cursor)
			suffix.Reply = packetText(t, v)
			suffix.B = suffix.Reply
			pairs := []evidence.Row{full, wait, suffix, full, wait, suffix}
			var scripts []evidence.Row
			for _, r := range pairs {
				scripts = append(scripts, evidence.Row{Kind: "script", Request: r.Request, Reply: r.Reply})
			}
			start := slices.IndexFunc(u.Rows, func(r evidence.Row) bool { return r.Kind == "world" })
			u.Rows = slices.Insert(slices.Clone(u.Rows), log+2, pairs...)
			u.Rows = slices.Insert(u.Rows, start, scripts...)
			u.Coverage = maps.Clone(u.Coverage)
			u.Coverage["exit.0"] += len(scripts)
			log += len(scripts)
			first := log + 2
			c.unit = u
			c.check(t, u, true)

			rewrite := func(v *wire.Response) {
				events := v.Data.(wire.LogData).Events
				events[len(events)-1].Event.Kind = "rewrite"
			}
			c.reply(t, "extra-log", log, rewrite)
			c.reply(t, "ordinary-log", first, rewrite)
			c.reply(t, "extra-wait", log-1, flipReady)
			c.multiplicity(t, "ordinary", first)

			// Even when the ordinary record and both copies of its pair
			// agree, they cannot contradict another identical read.
			conflict := func(name string, offset int, edit func(*wire.Response)) {
				t.Run(name, func(t *testing.T) {
					bad := u
					bad.Rows = slices.Clone(u.Rows)
					r := &bad.Rows[first+offset]
					v, err := wire.DecodeResponse([]byte(r.Reply))
					must(t, err)
					edit(&v)
					r.Reply = packetText(t, v)
					_, err = wire.DecodeResponse([]byte(r.Reply))
					must(t, err)
					r.B, bad.Rows[start+offset].Reply = r.Reply, r.Reply
					c.check(t, bad, false)
				})
			}
			conflict("scripted-log", 3, rewrite)
			conflict("scripted-wait", 4, flipReady)
			conflict("scripted-cursor", 5, rewrite)
		})
	}
}
