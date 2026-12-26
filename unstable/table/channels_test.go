package table_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/kernel/wire"
)

func room(id, kind, window string, members ...string) wire.Channel {
	return wire.Channel{ID: id, Kind: kind, Window: window, Members: members}
}

func send(n int, channel, window string) wire.Request {
	r := req("send", n)
	r.Channel = channel
	r.Window = window
	r.Text = fmt.Sprintf("message %d", n)
	return r
}

func inbox(seat, channel string, after int64) wire.Request {
	r := req("inbox", 0)
	r.Seat = seat
	r.Channel = channel
	r.After = &after
	return r
}

func (f *fixture) driver(t *testing.T) *table.Grant {
	t.Helper()
	g := f.grant(t, "A", table.Delegate, true)
	f.ViewedLocked(g)
	return g
}

func TestQuotasPerSeatAndWindow(t *testing.T) {
	for _, test := range []struct {
		kind  string
		limit int
	}{{"public", 1}, {"bilateral", 2}, {"bloc", 2}, {"staff", 0}} {
		t.Run(test.kind, func(t *testing.T) {
			f := setup(t)
			shell := f.enable(t, config(1, "L0"))
			ch := room("room", test.kind, "first", "A", "B")
			check(t, f.ChannelsLocked([]wire.Channel{ch}), "")
			r := send(2, "room", "first")
			reject(t, f.call(shell, r), "NOT_YOURS")
			d := f.grant(t, "A", table.Delegate, true)
			reject(t, f.call(d, r), "CONFIRM_REQUIRED")
			f.ViewedLocked(d)
			wantRemaining := func(n int) {
				t.Helper()
				v := status(t, f, d).Channels[0].Remaining
				if test.limit == 0 && v != nil || test.limit > 0 && (v == nil || *v != int64(n)) {
					t.Fatalf("remaining: %v want %d", v, n)
				}
				if status(t, f, f.p).Channels[0].Remaining != nil {
					t.Fatal("principal quota")
				}
			}
			wantRemaining(test.limit)
			r.Window = "closed"
			reject(t, f.call(d, r), "UNSUPPORTED")
			r.Window = "first"
			a := f.call(d, r)
			if must(t, a).(wire.SendData).MessageID != 1 {
				t.Fatal(a)
			}
			duplicate := f.call(d, r)
			must(t, duplicate)
			if !duplicate.Replayed {
				t.Fatal("send was repeated")
			}
			wantRemaining(test.limit - 1)
			must(t, f.call(f.p, send(3, "room", "first")))
			wantRemaining(test.limit - 1)
			f.RevokeLocked(d)
			reject(t, f.call(d, r), "NOT_YOURS")
			d = f.driver(t)
			if test.limit == 2 {
				must(t, f.call(d, send(4, "room", "first")))
			}
			if test.limit == 0 {
				for i := 4; i <= 8; i++ {
					must(t, f.call(d, send(i, "room", "first")))
				}
			} else {
				denial := f.call(d, send(9, "room", "first"))
				reject(t, denial, "ORDER_BLOCKED")
				if denial.Rev != 7 || len(denial.Now.Yours) != 1 {
					t.Fatal("policy denial lost authorized position")
				}
			}
			wantRemaining(0)
			b := f.grant(t, "B", table.Principal, false)
			cfg := config(1, "L0")
			cfg.Seat = "B"
			must(t, f.call(b, cfg))
			db := f.grant(t, "B", table.Delegate, true)
			f.ViewedLocked(db)
			rb := send(2, "room", "first")
			rb.Seat = "B"
			must(t, f.call(db, rb))
			wantRemaining(0)
			f.open(t, false)
			d = f.driver(t)
			wantRemaining(0)
			if test.limit > 0 {
				reject(t, f.call(d, send(9, "room", "first")), "ORDER_BLOCKED")
			}
			ch.Window = "second"
			check(t, f.ChannelsLocked([]wire.Channel{ch}), "")
			wantRemaining(test.limit)
			if !f.call(d, r).Replayed {
				t.Fatal("retry became a fresh delivery")
			}
			must(t, f.call(d, send(9, "room", "second")))
			wantRemaining(test.limit - 1)
		})
	}
}

func TestMembershipRotationAndPrivacy(t *testing.T) {
	f := setup(t)
	f.enable(t, config(1, "L0"))
	d := f.driver(t)
	b := f.grant(t, "B", table.Principal, false)
	c := f.grant(t, "C", table.Principal, false)
	ch := room("pair", "bilateral", "w", "B", "A")
	other := room("private", "staff", "w", "B")
	check(t, f.ChannelsLocked([]wire.Channel{other, ch}), "")
	ch.Members[0] = "C"
	state := status(t, f, d)
	if len(state.Channels) != 1 || strings.Join(state.Channels[0].Members, ",") != "A,B" {
		t.Fatal(state)
	}
	state.Channels[0].Members[0] = "C"
	*state.Channels[0].Remaining = 0
	r := send(2, "pair", "w")
	r.Text = "hidden <B & A> \n canary"
	must(t, f.call(d, r))
	query := req("status", 0)
	query.Seat = "C"
	before, _ := wire.Canonical(f.call(c, query))
	if bytes.Contains(before, []byte("pair")) || bytes.Contains(before, []byte("canary")) {
		t.Fatal("foreign channel disclosed")
	}
	reject(t, f.call(c, inbox("C", "pair", 0)), "NOT_YOURS")
	reject(t, f.call(b, inbox("A", "pair", 0)), "NOT_YOURS")
	reject(t, f.call(d, send(4, "private", "w")), "NOT_YOURS")
	ch.Members = []string{"A", "B"}
	check(t, f.ChannelsLocked([]wire.Channel{ch}), "")
	page := must(t, f.call(b, inbox("B", "pair", 0))).(wire.InboxData)
	if len(page.Messages) != 1 || page.Messages[0].Text != r.Text || page.After != 1 {
		t.Fatal(page)
	}
	page.Messages[0].Text = "mutated"
	if must(t, f.call(b, inbox("B", "pair", 0))).(wire.InboxData).Messages[0].Text != r.Text {
		t.Fatal("inbox alias")
	}
	ch.Members = []string{"A", "C"}
	check(t, f.ChannelsLocked([]wire.Channel{ch}), "")
	reject(t, f.call(b, inbox("B", "pair", 0)), "NOT_YOURS")
	reject(t, f.call(d, r), "NOT_YOURS")
	if len(status(t, f, b).Channels) != 0 {
		t.Fatal("former member knows room")
	}
	if *status(t, f, d).Channels[0].Remaining != 1 {
		t.Fatal("rotation reset quota")
	}
	empty := must(t, f.call(c, inbox("C", "pair", 0))).(wire.InboxData)
	if empty.After != 0 || len(empty.Messages) != 0 {
		t.Fatal("newcomer read history")
	}
	if must(t, f.call(d, send(3, "pair", "w"))).(wire.SendData).MessageID != 1 {
		t.Fatal("history gap")
	}
	reject(t, f.call(d, send(4, "pair", "w")), "ORDER_BLOCKED")
	check(t, f.ChannelsLocked(nil), "")
	check(t, f.ChannelsLocked([]wire.Channel{ch}), "")
	if len(must(t, f.call(c, inbox("C", "pair", 0))).(wire.InboxData).Messages) != 0 {
		t.Fatal("removed history restored")
	}
}

func TestPagingTextAndRoomValidation(t *testing.T) {
	f := setup(t)
	room1 := room("public", "public", "w", "A")
	room2 := room("local", "staff", "w", "A")
	check(t, f.ChannelsLocked([]wire.Channel{room1, room2}), "")
	for _, bad := range [][]wire.Channel{
		{room1, room1}, {room("x", "other", "w", "A")}, {room("x", "staff", "", "A")},
		{room("x", "staff", "w")}, {room("x", "public", "w", "a", "a")}, {room("x", "staff", "w", "?")},
	} {
		check(t, f.ChannelsLocked(bad), "USAGE")
	}
	for _, bad := range []string{"", strings.Repeat("z", 1001), string([]byte{0xff})} {
		r := send(1, "public", "w")
		r.Text = bad
		reject(t, f.call(f.p, r), "USAGE")
	}
	for i := 1; i <= 52; i++ {
		r := send(i, "public", "w")
		if i == 1 {
			r.Text = strings.Repeat("\U0001f642", 1000)
		}
		if must(t, f.call(f.p, r)).(wire.SendData).MessageID != int64(i) {
			t.Fatal("bad id")
		}
	}
	if must(t, f.call(f.p, send(53, "local", "w"))).(wire.SendData).MessageID != 1 {
		t.Fatal("cross-room gap")
	}
	f.open(t, false)
	for _, c := range []struct {
		after, last int64
		count       int
	}{{0, 50, 50}, {50, 52, 2}, {52, 52, 0}, {100, 100, 0}} {
		res := must(t, f.call(f.p, inbox("A", "public", c.after))).(wire.InboxData)
		if res.After != c.last || len(res.Messages) != c.count {
			t.Fatal(res)
		}
		for i, m := range res.Messages {
			if m.Window != "w" || m.Seat != "A" || m.MessageID != c.after+1+int64(i) {
				t.Fatal(m)
			}
		}
	}
	if f.store.syncs != 54 {
		t.Fatal("read or invalid command wrote snapshot")
	}
}

func TestUnrelatedTrafficCannotChangeTranscript(t *testing.T) {
	transcript := func(extra int) []byte {
		f := setup(t)
		b := f.grant(t, "B", table.Principal, false)
		hidden := room("secret", "staff", "w", "B")
		visible := room("visible", "public", "w", "A")
		check(t, f.ChannelsLocked([]wire.Channel{visible, hidden}), "")
		for i := 1; i <= extra; i++ {
			r := send(i, "secret", "w")
			r.Seat = "B"
			r.Text = "B-only canary"
			must(t, f.call(b, r))
			hidden.Members = []string{"B", fmt.Sprintf("guest%d", i)}
			check(t, f.ChannelsLocked([]wire.Channel{hidden, visible}), "")
		}
		f.open(t, false)
		var transcript []byte
		for _, r := range []wire.Request{req("status", 0), send(1, "visible", "w"),
			inbox("A", "visible", 0), inbox("A", "secret", 0), send(1, "visible", "w")} {
			reply := f.call(f.p, r)
			if r.Channel == "secret" {
				reject(t, reply, "NOT_YOURS")
			} else {
				must(t, reply)
			}
			packet, err := wire.Canonical(reply)
			if err != nil {
				t.Fatal(err)
			}
			transcript = append(transcript, packet...)
		}
		return transcript
	}
	if !bytes.Equal(transcript(0), transcript(7)) {
		t.Fatal("foreign edits changed visible responses")
	}
}
