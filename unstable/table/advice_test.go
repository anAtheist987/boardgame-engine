package table_test

import (
	"testing"
	"time"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/unstable/table"
)

func TestAdviceGrant(t *testing.T) {
	f := setup(t)
	_, code := f.AdviceLocked(f.p, time.Minute, kernel.Versions{Game: "DEMO"})
	check(t, code, "NOT_YOURS")
	cfg := config(1, "L2", order("spent", "total", "le", 2))
	cfg.Policy.Overrides = map[string]string{"auction": "L0"}
	player := f.enable(t, cfg)
	trusted := f.grant(t, "A", table.Delegate, true)
	_, code = f.AdviceLocked(trusted, time.Minute, kernel.Versions{Game: "DEMO"})
	check(t, code, "NOT_YOURS")
	a, code := f.AdviceLocked(f.p, 2*time.Hour, kernel.Versions{Game: "DEMO"})
	check(t, code, "")
	if !a.AdviceOnly() || a.Binding().Role != table.Delegate || a.Expires() != f.p.Expires() {
		t.Fatal("wrong advice scope")
	}
	f.ViewedLocked(a)
	r := move("bid")
	check(t, f.AdmitLocked(a, r, decision("forced")), "NOT_YOURS")
	must(t, f.call(f.p, req("activity", 2)))
	retired(t, player, true)
	retired(t, trusted, true)
	retired(t, a, false)
	if d := status(t, f, f.p); !d.Delegated || d.LeaseMs != 15000 {
		t.Fatal("lost advice or lease")
	}
	short, code := f.AdviceLocked(f.p, time.Second, kernel.Versions{Game: "DEMO"})
	check(t, code, "")
	_, code = f.GrantLocked(a.Binding(), time.Minute)
	check(t, code, "LEASE_HELD")
	key := req("activity", 3)
	key.Input = "key"
	must(t, f.call(f.p, key))
	digest, _ := wire.Digest(status(t, f, f.p).Policy)
	pv := &wire.PreviewData{Events: []wire.VisibleEvent{{Kind: "spent", Fields: wire.Fields{"total": int64(1)}}}}
	guard := func() string { return f.CheckAdviceLocked(f.p, a, key.CommandID, digest, r, pv) }
	check(t, guard(), "")
	pv.Events[0].Fields["total"] = int64(3)
	check(t, guard(), "ORDER_BLOCKED")
	delete(pv.Events[0].Fields, "total")
	check(t, guard(), "CONFIRM_REQUIRED")
	pv.Events[0].Fields["total"] = int64(1)
	f.SpendKeyLocked(f.p, key.CommandID)
	check(t, guard(), "CONFIRM_REQUIRED")
	must(t, f.call(f.p, req("activity", 4)))
	must(t, f.call(f.p, key)) // replay must not restore an old key
	check(t, guard(), "CONFIRM_REQUIRED")
	f.clock = f.clock.Add(time.Second)
	retired(t, a, false)
	check(t, f.AuthorizeLocked(short, wire.Request{Cmd: "view", Match: "m", Seat: "A"}), "NOT_YOURS")
	retired(t, short, true)
	cfg.CommandID = "policy_replace_001"
	must(t, f.call(f.p, cfg))
	retired(t, a, true)
	b, code := f.AdviceLocked(f.p, time.Minute, kernel.Versions{Game: "DEMO"})
	check(t, code, "")
	f.RevokeLocked(f.p)
	retired(t, b, true)
}
