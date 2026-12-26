package table_test

import (
	"testing"

	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/kernel/wire"
)

func catalog() table.Catalog {
	return table.Catalog{
		{"bid", "slot", "amount"}: "int", {"bid", "slot", "side"}: "string",
		{"bid", "slot", "cards"}: "ids", {"bid", "spent", "total"}: "int",
		{"bid", "moved", "safe"}: "bool", {"bid", "moved", "to"}: "string",
		{"undo", "slot", "to"}: "int", {"draft.add", "slot", "amount"}: "int",
	}
}

func order(source, field, op string, v any) wire.Order {
	return wire.Order{Kind: "bid", Source: source, Field: field, Op: op, Value: v}
}

func num(field string, n int64) wire.Step { return wire.Step{Name: field, Number: &n} }

func TestStrictestLevelAndPhase(t *testing.T) {
	for i, c := range []struct {
		level, phase string
		tags         []string
		ok           bool
	}{
		{"L0", "play", []string{"strategic"}, true},
		{"L1", "play", []string{"operational", "mechanical"}, true},
		{"L1", "play", []string{"operational", "strategic"}, false},
		{"L1", "play", []string{"strategic", "mechanical"}, false},
		{"L1", "play", []string{"forced"}, true},
		{"L1", "auction", []string{"strategic"}, true},
		{"L0", "blocked", []string{"forced"}, false},
		{"L2", "auction", []string{"operational"}, true},
		{"L2", "play", []string{"mechanical"}, false},
		{"L0", "play", nil, false},
		{"L0", "play", []string{"unclassified"}, false},
		{"L0", "play", []string{"forced", "strategic"}, false},
		{"L0", "play", []string{"mechanical", "mechanical"}, false},
		{"L0", "", []string{"operational"}, false},
	} {
		f := setup(t)
		r := config(1, c.level)
		r.Policy.Overrides = map[string]string{"auction": "L0", "blocked": "L2"}
		g := f.enable(t, r)
		d := decision(c.tags...)
		d.Phase = c.phase
		d.Confirmed = true
		got := f.AdmitLocked(g, move("bid"), d)
		if c.ok && got != "" || !c.ok && got != "CONFIRM_REQUIRED" {
			t.Fatalf("case %d: %+v got %s", i, c, got)
		}
		preview := move("bid")
		preview.Cmd = "preview"
		preview.CommandID = ""
		check(t, f.AuthorizeLocked(g, preview), "")
		check(t, f.AdmitLocked(f.p, move("bid"), d), "")
		if f.store.syncs != 1 {
			t.Fatal("preview or admission wrote table history")
		}
	}
}

func TestOrderCatalog(t *testing.T) {
	f := setup(t)
	g := f.enable(t, config(1, "L0"))
	for _, o := range []wire.Order{
		order("unknown", "total", "eq", 1), order("spent", "hidden", "le", 1),
		order("spent", "total", "eq", "1"), order("slot", "amount", "excludes", "A"),
		order("slot", "cards", "eq", "A"), order("slot", "side", "le", 1),
		order("moved", "safe", "eq", 0), order("moved", "safe", "eq", "false"),
		order("moved", "to", "eq", true), order("slot", "cards", "excludes", ""),
		{Kind: "foreign", Source: "slot", Field: "side", Op: "eq", Value: "A"},
	} {
		reject(t, f.call(f.p, config(2, "L1", o)), "USAGE")
		retired(t, g, false)
	}
	if f.store.syncs != 1 {
		t.Fatal("catalog failures changed storage")
	}
	must(t, f.call(f.p, config(2, "L1", order("moved", "safe", "eq", true))))
	retired(t, g, true)
}

func TestSlotOrders(t *testing.T) {
	f := setup(t)
	g := f.enable(t, config(1, "L0",
		order("slot", "amount", "ge", 1), order("slot", "amount", "le", 2),
		order("slot", "cards", "excludes", "secret"), order("slot", "side", "eq", "right")))
	side := wire.Step{Name: "side", IDs: []string{"right"}}
	cards := wire.Step{Name: "cards", IDs: []string{}}
	a := decision("mechanical")
	a.Preview.Stop = &wire.Stop{Reason: "private"}
	try := func(code string, steps ...wire.Step) {
		t.Helper()
		check(t, f.AdmitLocked(g, move("bid", steps...), a), code)
	}
	try("", num("amount", 1), cards, side)
	try("", num("amount", 2), wire.Step{Name: "cards", IDs: []string{"one", "two"}}, side)
	try("ORDER_BLOCKED", num("amount", 3), cards, side)
	try("ORDER_BLOCKED", num("amount", 0))
	try("ORDER_BLOCKED", num("amount", 1), cards, side, num("amount", 5))
	try("ORDER_BLOCKED", num("amount", 2), wire.Step{Name: "cards", IDs: []string{"secret"}}, side)
	try("ORDER_BLOCKED", num("amount", 2), cards, wire.Step{Name: "side", IDs: []string{"left"}})
	try("CONFIRM_REQUIRED", num("amount", 2), cards)
	try("CONFIRM_REQUIRED", num("amount", 2), num("cards", 2), side)
	try("CONFIRM_REQUIRED", num("amount", 2), cards, wire.Step{Name: "side", IDs: []string{"x", "y"}})
	check(t, f.AdmitLocked(g, move("other"), a), "")
}

func TestVisiblePrefixOrders(t *testing.T) {
	f := setup(t)
	g := f.enable(t, config(1, "L0", order("spent", "total", "le", 3),
		order("moved", "safe", "eq", true), order("moved", "to", "eq", "sea")))
	spent := func(v any) wire.VisibleEvent {
		return wire.VisibleEvent{Kind: "spent", Fields: wire.Fields{"total": v}}
	}
	moved := func(ok bool, where string) wire.VisibleEvent {
		return wire.VisibleEvent{Kind: "moved", Fields: wire.Fields{"safe": ok, "to": where}}
	}
	yes := moved(true, "sea")
	try := func(code string, stop bool, events ...wire.VisibleEvent) {
		t.Helper()
		d := decision("operational")
		d.Preview.Events = events
		if stop {
			d.Preview.Stop = &wire.Stop{Reason: "random"}
		}
		check(t, f.AdmitLocked(g, move("bid"), d), code)
	}
	try("", false, spent(3), spent(int64(2)), yes, wire.VisibleEvent{Kind: "other"})
	try("", false, spent(int8(1)), spent(int16(2)), spent(int32(3)), yes)
	try("CONFIRM_REQUIRED", false, yes)
	try("CONFIRM_REQUIRED", false, spent(3), wire.VisibleEvent{Kind: "moved"})
	try("CONFIRM_REQUIRED", false, spent("2"), yes)
	try("CONFIRM_REQUIRED", true, spent(2), yes)
	try("ORDER_BLOCKED", true, spent(2), yes, spent(4))
	try("ORDER_BLOCKED", false, spent(3), yes, moved(false, "sea"))
	try("ORDER_BLOCKED", false, moved(true, "port"))
	try("ORDER_BLOCKED", false, spent(nil), spent(10))
	check(t, f.AdmitLocked(g, move("bid"), table.Decision{Tags: []string{"forced"}}), "CONFIRM_REQUIRED")
}

func TestControlAndDraftOrders(t *testing.T) {
	f := setup(t)
	g := f.enable(t, config(1, "L0",
		wire.Order{Kind: "undo", Source: "slot", Field: "to", Op: "ge", Value: 3},
		wire.Order{Kind: "draft.add", Source: "slot", Field: "amount", Op: "eq", Value: 2}))
	r := move("draft.add", wire.Step{Name: "itemId", IDs: []string{"i"}}, num("amount", 3))
	r.Cmd = "draft"
	check(t, f.AdmitLocked(g, r, decision("operational")), "ORDER_BLOCKED")
	r.Action.Path[2] = num("amount", 2)
	check(t, f.AdmitLocked(g, r, decision("operational")), "")
	to := int64(1)
	r.Cmd = "undo"
	r.Basis = "ctl.undo@5"
	r.Action = nil
	r.To = &to
	check(t, f.AdmitLocked(g, r, decision()), "ORDER_BLOCKED")
	to = 3
	check(t, f.AdmitLocked(g, r, decision()), "")
	g = f.enable(t, config(2, "L1"))
	check(t, f.AdmitLocked(g, r, decision()), "CONFIRM_REQUIRED")
}
