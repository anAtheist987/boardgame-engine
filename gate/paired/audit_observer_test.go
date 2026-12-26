//go:build bge_test

package paired

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/gate/stream"
	"bge.invalid/engine/gate/trace"
	"bge.invalid/engine/gate/trace/journal"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/wire"
)

// Add visible setup events to the synthetic solo walk without advancing
// the turn. The executor contributes the first (created) event itself.
type pageProvider struct {
	soloProvider
	count int
}

func (p pageProvider) Setup(tx *game.Tx[soloState], cfg wire.Config) error {
	for range p.count - 2 {
		if err := tx.Emit(soloFact("detail")); err != nil {
			return err
		}
	}
	return p.soloProvider.Setup(tx, cfg)
}

func (p pageProvider) Reduce(s soloState, f game.Fact) (soloState, error) {
	if f.Kind == "detail" {
		return s, nil
	}
	return p.soloProvider.Reduce(s, f)
}

func pageAdapter(count int) gate.Adapter {
	a := soloAdapter()
	original := a.Game.GatePrivacy
	a.Game.GatePrivacy = func(cfg wire.Config) (plugin.GateMarkers, error) {
		m, err := original(cfg)
		load := m.Load
		m.Load = func(root string) (game.Factory, error) {
			f, err := load(root)
			return game.Bind[soloState](pageProvider{soloProvider{true}, count}, f.Versions, f.Privacy), err
		}
		return m, err
	}
	return a
}

type observerControl struct {
	unit  evidence.Unit
	check func(*testing.T, evidence.Unit, bool)
}

func newObserverControl(t *testing.T, a gate.Adapter) observerControl {
	t.Helper()
	plan, scope, err := CertificationPlan(a)
	must(t, err)
	s := plan.Seeds[0]
	cfg, err := wire.Canonical(a.Setups[s.Setup])
	must(t, err)
	c := plan.Checks[s.Setup]
	m := Manifest{Plan: plan, Scope: scope, Setups: []string{string(cfg)}}
	if !m.validChecks() || len(c.Partitions) == 0 {
		t.Fatal("invalid marked fixture")
	}
	seed := trace.Seed{SeedHex: fmt.Sprintf("%x", play.Seed(s.Seed)), Seats: a.Setups[s.Setup].Seats, ConfigDigest: "sha256:" + bridge.Sum(cfg)}
	var frame bytes.Buffer
	must(t, walk(a, 0, s, &frame, &c))
	var terminal stream.Terminal
	payload, err := journal.Unpack(frame.Bytes(), &terminal)
	must(t, err)
	p, segment, _, err := readAudit(payload, auditBounds)
	must(t, err)
	control := observerControl{unit: *p.Privacy}
	control.check = func(t *testing.T, u evidence.Unit, accept bool) {
		t.Helper()
		x := p
		x.Privacy = &u
		if (x.verify(plan.Game, string(cfg), c) == nil) != accept {
			t.Fatal("unexpected direct verdict")
		}
		// Rebuild both seals with the release writer. Prove the frame
		// and trace are intact even for a rejected observation.
		raw, err := journal.Pack(x, segment)
		must(t, err)
		encoded, err := x.pack(segment)
		must(t, err)
		resealed, err := journal.Pack(terminal, encoded)
		must(t, err)
		var sample stream.Terminal
		body, err := journal.Unpack(resealed, &sample)
		must(t, err)
		got, tail, digest, err := readAudit(body, auditBounds)
		must(t, err)
		if sample.Index != 0 || !reflect.DeepEqual(sample, terminal) || got.Input != s ||
			digest != journal.Sum(raw) || !reflect.DeepEqual(got, x) || !bytes.Equal(tail, segment) || !got.matches(tail) {
			t.Fatal("changed before judgment")
		}
		w, err := trace.Segment(io.Discard, 0, plan.Game, seed, rowLimit)
		must(t, err)
		must(t, w.ResumeUnit(tail))
		must(t, w.CheckTerminal(bytesOf(sample)))
		decoded, sum, err := m.unpackAudit(0, body)
		if (err == nil) != accept || accept && (sum != digest || !bytes.Equal(decoded, segment)) {
			t.Fatal("unexpected resealed audit result", err)
		}
	}
	control.check(t, control.unit, true)
	return control
}

func (c observerControl) index(t *testing.T, seq int64, cmd string, page int) int {
	t.Helper()
	for i, r := range c.unit.Rows {
		if r.Kind == "pair" && r.Seq == seq && strings.Contains(r.Request, `"cmd":"`+cmd+`"`) {
			if page == 0 {
				return i
			}
			page--
		}
	}
	t.Fatal("missing probe", seq, cmd, page)
	return -1
}

func (c observerControl) reject(t *testing.T, name string, i int, edit func(*evidence.Row)) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		u := c.unit
		u.Rows = slices.Clone(u.Rows)
		r := &u.Rows[i]
		edit(r)
		r.B = r.Reply
		if *r == c.unit.Rows[i] {
			t.Fatal("ineffective mutation")
		}
		c.check(t, u, false)
	})
}

func (c observerControl) multiplicity(t *testing.T, name string, i int) {
	t.Helper()
	t.Run(name+"-missing", func(t *testing.T) {
		u := c.unit
		u.Rows = slices.Delete(slices.Clone(u.Rows), i, i+1)
		c.check(t, u, false)
	})
	t.Run(name+"-duplicate", func(t *testing.T) {
		u := c.unit
		u.Rows = slices.Insert(slices.Clone(u.Rows), i, u.Rows[i])
		c.check(t, u, false)
	})
}

func packetText(t *testing.T, v any) string {
	t.Helper()
	b, err := wire.Canonical(v)
	must(t, err)
	return string(b)
}

func (c observerControl) reply(t *testing.T, name string, i int, edit func(*wire.Response)) {
	t.Helper()
	v, err := wire.DecodeResponse([]byte(c.unit.Rows[i].Reply))
	must(t, err)
	edit(&v)
	raw := packetText(t, v)
	_, err = wire.DecodeResponse([]byte(raw))
	must(t, err)
	c.reject(t, name, i, func(r *evidence.Row) { r.Reply = raw })
}

func flipReady(v *wire.Response) {
	d := v.Data.(wire.WaitData)
	d.TimedOut = !d.TimedOut
	v.Data = d
}

func TestAuditObserverPackets(t *testing.T) {
	c := newObserverControl(t, soloAdapter())
	wait := c.index(t, 1, "wait", 0)
	log := c.index(t, 1, "log", 0)
	for cmd, i := range map[string]int{"wait": wait, "log": log} {
		c.multiplicity(t, cmd, i)
		c.reject(t, cmd+"-duplicate-key", i, func(r *evidence.Row) { r.Request = `{"cmd":"view",` + r.Request[1:] })
		c.reject(t, cmd+"-space", i, func(r *evidence.Row) { r.Request += " " })
		c.reject(t, cmd+"-match", i, func(r *evidence.Row) { r.Request = strings.Replace(r.Request, `"match":"g"`, `"match":"other"`, 1) })
		c.reject(t, cmd+"-seat", i, func(r *evidence.Row) { r.Request = strings.Replace(r.Request, `"seat":"A"`, `"seat":"B"`, 1) })
		c.reject(t, cmd+"-equal-padding", i, func(r *evidence.Row) { r.Reply += " " })
		c.reject(t, cmd+"-malformed", i, func(r *evidence.Row) { r.Reply = "{" })
		c.reject(t, cmd+"-duplicate-reply-key", i, func(r *evidence.Row) { r.Reply = `{"ok":true,` + r.Reply[1:] })
		c.reply(t, cmd+"-revision", i, func(v *wire.Response) { v.Rev++ })
		c.reply(t, cmd+"-now", i, func(v *wire.Response) { v.Now.Where = []string{"other"} })
		c.reply(t, cmd+"-next", i, func(v *wire.Response) { v.Next = nil })
		c.reply(t, cmd+"-link", i, func(v *wire.Response) { v.Links.View = "other" })
	}
	c.reject(t, "wrong-command", wait, func(r *evidence.Row) { r.Request = c.unit.Rows[log].Request })
	c.reject(t, "wrong-data", log, func(r *evidence.Row) { r.Reply = c.unit.Rows[wait].Reply })
	c.reject(t, "wrong-anchor", wait, func(r *evidence.Row) { r.Seq++ })
	c.reject(t, "timeout", wait, func(r *evidence.Row) { r.Request = strings.Replace(r.Request, `"timeout":1`, `"timeout":2`, 1) })
	c.reject(t, "after", wait, func(r *evidence.Row) { r.Request = `{"after":0,` + r.Request[1:] })
	c.reject(t, "limit", log, func(r *evidence.Row) { r.Request = strings.Replace(r.Request, `"limit":200`, `"limit":50`, 1) })
	c.reply(t, "prompt", wait, flipReady)
	c.reply(t, "terminal-empty-hand", c.index(t, 2, "wait", 0), flipReady)
	c.reply(t, "changed-view", wait, func(v *wire.Response) {
		d := v.Data.(wire.WaitData)
		d.View.Entities = nil
		v.Data = d
	})
	for _, kind := range []string{"draws", "unchanged"} {
		i := slices.IndexFunc(c.unit.Rows, func(r evidence.Row) bool { return r.Kind == kind })
		if i < 0 {
			t.Fatal("missing anchor", kind)
		}
		c.multiplicity(t, kind, i)
	}
}

func TestAuditObserverPages(t *testing.T) {
	for _, count := range []int{199, 200, 201} {
		t.Run(number(count), func(t *testing.T) {
			c := newObserverControl(t, pageAdapter(count))
			first := c.index(t, 1, "log", 0)
			last := c.index(t, 1, "log", count/200)
			v, err := wire.DecodeResponse([]byte(c.unit.Rows[last].Reply))
			must(t, err)
			page := v.Data.(wire.LogData)
			if len(page.Events) != count%200 || page.After != int64(count) {
				t.Fatal("wrong boundary")
			}
			c.multiplicity(t, "last", last)
			c.reply(t, "gap", first, func(v *wire.Response) {
				d := v.Data.(wire.LogData)
				d.Events = slices.Delete(d.Events, 10, 11)
				v.Data = d
			})
			c.reply(t, "future-batch", first, func(v *wire.Response) {
				v.Data.(wire.LogData).Events[5].Rev++
			})
			c.reply(t, "empty-opening", first, func(v *wire.Response) { v.Data = wire.LogData{} })
			c.reply(t, "rewritten-prefix", c.index(t, 2, "log", 0), func(v *wire.Response) {
				v.Data.(wire.LogData).Events[10].Event.Kind = "replaced"
			})
			c.reply(t, "writer-event", c.index(t, 2, "log", count/200), func(v *wire.Response) {
				v.Data.(wire.LogData).Events[count%200].Event.Kind = "replaced"
			})
			if count >= 200 {
				c.reject(t, "stale", last, func(r *evidence.Row) { r.Request = c.unit.Rows[first].Request })
			}
			if count == 200 {
				c.reply(t, "empty-cursor", last, func(v *wire.Response) { v.Data = wire.LogData{After: 199} })
			}
		})
	}
}

func TestAuditObserverTape(t *testing.T) {
	c := newObserverControl(t, pageAdapter(200))
	t.Run("checkpoint-credit", func(t *testing.T) {
		// Forge one extra exchange by using the restore as its ordinary
		// record. The restore hash and all coverage counters still agree.
		u := c.unit
		i := c.index(t, 2, "wait", 0)
		j := c.index(t, 2, "view", 0)
		k := slices.IndexFunc(u.Rows, func(r evidence.Row) bool { return r.Kind == "restore" && r.Seq == 2 })
		u.Rows = slices.Insert(slices.Clone(u.Rows), j, u.Rows[i])
		u.Rows[k].Request, u.Rows[k].Reply = u.Rows[i].Request, u.Rows[i].Reply
		c.check(t, u, false)
	})
	for _, cmd := range []string{"wait", "log"} {
		t.Run(cmd, func(t *testing.T) {
			// Record a scripted read identical to the first extra probe.
			// Keep the open pair and full log series in producer order.
			u := c.unit
			i := c.index(t, 1, cmd, 0)
			pair := u.Rows[i]
			view := slices.IndexFunc(u.Rows, func(r evidence.Row) bool { return r.Kind == "view" })
			viewPair := c.index(t, 1, "view", 0)
			u.Rows = slices.Insert(slices.Clone(u.Rows), viewPair+1, pair)
			u.Rows = slices.Insert(u.Rows, view+1, evidence.Row{Kind: "script", Request: pair.Request, Reply: pair.Reply})
			u.Coverage = maps.Clone(u.Coverage)
			u.Coverage["exit.0"]++
			twin := observerControl{unit: u, check: c.check}
			twin.check(t, u, true)
			twin.multiplicity(t, "identical", viewPair+2)
			t.Run("scripted-variant", func(t *testing.T) {
				// Change only the scripted result and its exact pair.
				other := c.unit.Rows[viewPair].Reply
				u.Rows[view+1].Reply = other
				u.Rows[viewPair+2].Reply, u.Rows[viewPair+2].B = other, other
				twin.check(t, u, false)
			})
		})
	}
}

func TestAuditObserverStrict(t *testing.T) {
	c := newObserverControl(t, markedAdapter())
	var idle, behind bool
	for i, r := range c.unit.Rows {
		if r.Kind != "pair" || !strings.Contains(r.Request, `"cmd":"wait"`) {
			continue
		}
		v, err := wire.DecodeResponse([]byte(r.Reply))
		must(t, err)
		if !idle && v.Data.(wire.WaitData).TimedOut {
			idle = true
			c.reply(t, "idle", i, flipReady)
			c.reject(t, "different-observer", i, func(x *evidence.Row) {
				x.Seat = "A"
				if x.Seat == r.Seat {
					x.Seat = "B"
				}
			})
		}
		if !behind && v.Rev < r.Seq {
			behind = true
			c.reply(t, "global-sequence", i, func(v *wire.Response) { v.Rev = r.Seq })
		}
		if idle && behind {
			return
		}
	}
	t.Fatal("missing idle or seat-local revision control")
}
