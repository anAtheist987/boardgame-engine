package plugin

import (
	"maps"
	"slices"
)

// Catalog holds the games selected by the program embedding a host. Keeping
// loaders behind a value lets host.Config stay independent of the factory API.
// The zero value selects no games.
type Catalog struct{ games []Game }

// Compose snapshots the registrations, including book admissions and setup
// data. Loaders run at host startup using the engine-selected installation.
func Compose(games ...Game) Catalog {
	entries := slices.Clone(games)
	for i := range entries {
		g := &entries[i]
		g.Books = slices.Clone(g.Books)
		g.GateSchedule = slices.Clone(g.GateSchedule)
		g.GateSetups = slices.Clone(g.GateSetups)
		for j := range g.GateSetups {
			setup := &g.GateSetups[j]
			setup.Seats = slices.Clone(setup.Seats)
			setup.Variants = maps.Clone(setup.Variants)
		}
	}
	return Catalog{games: entries}
}

// Entries returns a detached copy of the original registrations for the
// composer. It never supplies a host's live registry or loaded factories.
func Entries(c Catalog) []Game { return Compose(c.games...).games }
