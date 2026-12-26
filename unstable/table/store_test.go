package table_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/kernel/wire"
)

func TestTableDedupeAndRecovery(t *testing.T) {
	f := setup(t)
	r := config(1, "L0", order("slot", "amount", "le", int64(wire.MaxInt-1)))
	r.Policy.Overrides = map[string]string{"final": "L2"}
	out := f.call(f.p, r)
	must(t, out)
	original, _ := wire.Canonical(out)
	old := f.p
	g := f.driver(t)
	foreign := req("status", 0)
	foreign.Seat = "B"
	reject(t, f.call(g, foreign), "NOT_YOURS")
	foreign.Seat = "A"
	foreign.Match = "other"
	reject(t, f.call(g, foreign), "NOT_YOURS")

	// No alias into either the effective policy or the durable reply.
	data := out.Data.(wire.ConfigureData)
	data.Policy.Orders[0].Op = "ge"
	data.Policy.Overrides["final"] = "L1"
	r.Policy.Orders[0].Value = int64(0)
	r.Policy.Overrides["final"] = "L0"
	public := status(t, f, g)
	public.Policy.Orders[0].Value = int64(8)
	public.Policy.Overrides["final"] = "L1"
	check(t, f.AdmitLocked(g, move("bid", num("amount", wire.MaxInt)), decision("forced")), "ORDER_BLOCKED")
	check(t, f.AdmitLocked(g, move("bid", num("amount", wire.MaxInt-1)), decision("forced")), "")
	d := decision("mechanical")
	d.Phase = "final"
	check(t, f.AdmitLocked(g, move("bid", num("amount", 1)), d), "CONFIRM_REQUIRED")
	reject(t, f.call(old, r), "ID_REUSE")
	reject(t, f.call(old, req("activity", 1)), "ID_REUSE")
	gameWrite := move("bid")
	gameWrite.CommandID = r.CommandID
	check(t, f.AdmitLocked(old, gameWrite, decision()), "")
	if f.store.syncs != 1 {
		t.Fatal("failure reserved a command")
	}

	f.open(t, false)
	reject(t, f.call(old, r), "NOT_YOURS")
	reject(t, f.call(g, req("status", 0)), "NOT_YOURS")
	if status(t, f, f.p).Delegated {
		t.Fatal("grant survived restart")
	}
	g = f.driver(t)
	check(t, f.AdmitLocked(g, move("bid", num("amount", wire.MaxInt)), decision("forced")), "ORDER_BLOCKED")
	r.Policy.Overrides["final"] = "L2"
	r.Policy.Orders[0].Value = int64(wire.MaxInt - 1)
	dup := f.HandleLocked(f.p, r, wire.Response{})
	must(t, dup)
	if !dup.Replayed {
		t.Fatal("missing replay")
	}
	dup.Replayed = false
	got, _ := wire.Canonical(dup)
	if !bytes.Equal(original, got) || f.store.syncs != 1 {
		t.Fatal("reconstructed a different result")
	}
	retired(t, g, false)

	// Replaying an older configure must leave a later revocation intact.
	must(t, f.call(f.p, req("revoke", 2)))
	f.open(t, false)
	if !f.call(f.p, r).Replayed || status(t, f, f.p).Policy.Enabled {
		t.Fatal("reapplied old policy")
	}
	if !f.call(f.p, req("revoke", 2)).Replayed || f.store.syncs != 2 {
		t.Fatal("duplicate revoke stored")
	}
}

func TestUncertainSyncAndExactRetry(t *testing.T) {
	for _, failure := range []string{"before", "after"} {
		t.Run(failure, func(t *testing.T) {
			f := setup(t)
			check(t, f.ChannelsLocked([]wire.Channel{room("room", "public", "w", "A")}), "")
			g := f.enable(t, config(1, "L0"))
			f.store.fail = failure
			r := send(2, "room", "w")
			r.Text = "canary <private> & text"
			out := f.call(f.p, r)
			reject(t, out, "OUTCOME_UNKNOWN")
			packet, _ := wire.Canonical(out)
			if bytes.Contains(packet, []byte("canary")) {
				t.Fatal("storage error leaked")
			}
			retired(t, g, true)
			retired(t, f.p, true)
			_, code := f.GrantLocked(f.p.Binding(), time.Minute)
			check(t, code, "STORE_FAULT")
			check(t, f.ChannelsLocked(nil), "STORE_FAULT")
			f.store.fail = ""
			f.open(t, true)
			if status(t, f, f.p).LeaseMs != 15000 {
				t.Fatal("uncertain restart unprotected")
			}
			out = f.call(f.p, r)
			must(t, out)
			if out.Replayed != (failure == "after") {
				t.Fatalf("replay after %s error: %v", failure, out)
			}
			page := must(t, f.call(f.p, inbox("A", "room", 0))).(wire.InboxData)
			if page.After != 1 || len(page.Messages) != 1 || page.Messages[0].Text != r.Text {
				t.Fatal(page)
			}
			if !f.call(f.p, r).Replayed {
				t.Fatal("subsequent retry was not replayed")
			}
		})
	}
}

func TestRecoveryLease(t *testing.T) {
	f := setup(t)
	g := f.enable(t, config(1, "L0"))
	r := req("activity", 2)
	must(t, f.call(f.p, r))
	f.clock = f.clock.Add(12 * time.Second)
	must(t, f.call(f.p, req("activity", 3)))
	if status(t, f, f.p).LeaseMs != 15000 {
		t.Fatal("fresh input did not renew")
	}
	f.clock = f.clock.Add(-time.Hour)
	if status(t, f, f.p).LeaseMs != 15000 {
		t.Fatal("clock rollback changed lease")
	}
	f.clock = f.clock.Add(2 * time.Hour)
	f.open(t, false)
	if status(t, f, f.p).LeaseMs != 15000 {
		t.Fatal("recovered without a lease")
	}
	f.clock = f.clock.Add(14 * time.Second)
	if !f.call(f.p, r).Replayed || status(t, f, f.p).LeaseMs != 1000 {
		t.Fatal("recovered retry renewed lease")
	}
	_, code := f.GrantLocked(g.Binding(), time.Minute)
	check(t, code, "LEASE_HELD")
	f.clock = f.clock.Add(time.Second)
	f.driver(t)
}

func TestRejectWrongOrDamagedStore(t *testing.T) {
	f := setup(t)
	f.enable(t, config(1, "L0", order("slot", "amount", "le", 3)))
	cfg := table.Config{Match: "m", Store: f.store, Catalog: catalog()}
	assert := func(cfg table.Config) {
		t.Helper()
		s, err := table.Open(cfg)
		if err == nil || s != nil || strings.Contains(err.Error(), "canary") {
			t.Fatal("opened invalid store", err)
		}
	}
	assert(table.Config{})
	assert(table.Config{Match: "other", Store: f.store, Catalog: catalog()})
	assert(table.Config{Match: "m", Store: f.store})
	f.store.fail = "load"
	assert(cfg)
	f.store.fail = ""
	data := f.store.data
	f.store.data = bytes.Replace(data, []byte("amount"), []byte("target"), 1)
	assert(cfg)
	f.store.data = data[:len(data)/2]
	assert(cfg)
	f.store.data = []byte("null")
	assert(cfg)
}
