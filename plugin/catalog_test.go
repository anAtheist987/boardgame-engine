package plugin_test

import (
	"testing"

	"bge.invalid/engine/plugin"
	"bge.invalid/engine/wire"
)

func TestCatalogCopiesRegistrations(t *testing.T) {
	g := plugin.Game{
		ID: "TOY", Books: []string{"TOY"},
		GateSetups:   []wire.Config{{Scenario: "single", Seats: []string{"A"}, Variants: wire.Fields{"mode": "first"}}},
		GateSchedule: []plugin.SeedRange{{Count: 1}},
	}
	c := plugin.Compose(g)
	change := func(g plugin.Game) {
		g.Books[0] = "other"
		g.GateSchedule[0].Count = 2
		g.GateSetups[0].Scenario = "other"
		g.GateSetups[0].Seats[0] = "B"
		g.GateSetups[0].Variants["mode"] = "second"
	}
	check := func() {
		t.Helper()
		got := plugin.Entries(c)[0]
		setup := got.GateSetups[0]
		if got.Books[0] != "TOY" || got.GateSchedule[0].Count != 1 ||
			setup.Scenario != "single" || setup.Seats[0] != "A" || setup.Variants["mode"] != "first" {
			t.Fatal("shared registration data", got)
		}
	}
	change(g)
	check()
	change(plugin.Entries(c)[0])
	check()
}
