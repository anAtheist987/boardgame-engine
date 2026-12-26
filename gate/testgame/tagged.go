//go:build bge_test

package testgame

import (
	"slices"
	"strconv"

	"bge.invalid/engine/game"
	"bge.invalid/engine/plugin"

	"bge.invalid/engine/toolkit/secret"
	"bge.invalid/engine/wire"
)

type faults struct {
	name              string
	marked            bool
	calls, reductions int64
}

func Mutant(name string) *Game   { return &Game{faults{name: name}} }
func Marked(name string) *Game   { return &Game{faults{name: name, marked: true}} }
func Marker(owner string) string { return "probe_73f2_hand_" + owner + "_" }

// Markers supplies disposable tagged twins for the paired synthetic catalog.
func Markers(cfg wire.Config) (plugin.GateMarkers, error) {
	if !slices.Equal(cfg.Seats, Config().Seats) {
		return plugin.GateMarkers{}, invalid()
	}
	m := plugin.GateMarkers{Load: func(string) (game.Factory, error) {
		return game.Bind[State](Marked(""), Versions(), "uncertified"), nil
	}}
	for _, seat := range cfg.Seats {
		m.Partitions = append(m.Partitions, plugin.GatePartition{Owner: seat, Label: "hand." + seat, Token: Marker(seat)})
	}
	return m, nil
}
func (f faults) marker(owner string) string {
	if f.marked {
		return Marker(owner)
	}
	return ""
}
func (f faults) alterView(s State, seat string, fields wire.Fields) {
	if f.fault("view") {
		fields["other"] = other(s, seat)[0].Fields["card"]
	}
}
func (f faults) alterPage(s State, seat string, c *string, n *wire.ActionNode) {
	if f.fault("label") && c != nil {
		n.Options[0].Label = other(s, seat)[0].Fields["card"].(string)
	}
	if f.fault("total") {
		*n.Total += int64(len(other(s, seat)))
	}
}
func (f faults) fault(name string) bool { return f.name == name }
func (f *faults) drift() int64 {
	if !f.fault("reduce") {
		return 0
	}
	f.reductions++
	return f.reductions
}
func (f *faults) previewTarget(s string) string {
	if f.fault("prefix") {
		f.calls++
		if f.calls%3 == 1 {
			return "changed"
		}
	}
	return s
}
func other(s State, seat string) []secret.Part {
	seats := Config().Seats
	return s.hands.Observe(seats[(slices.Index(seats, seat)+1)%len(seats)])
}

// One card and a possible reserve are private to each owner. The score
// discloses only the units digit of the first card, retained on resample.
func (g *Game) TestResample(s State, observer string, seed [32]byte) (State, []string, error) {
	var changed []string
	old := s.hands
	s.hands = secret.Store{}
	for i, owner := range Config().Seats {
		parts := old.Observe(owner)
		card := parts[0].Fields["card"].(string)
		n, err := strconv.ParseInt(card[len(card)-2:], 10, 64)
		if err != nil {
			return s, nil, err
		}
		if len(parts) == 2 {
			n += 16
		}
		if owner == observer {
			if err := s.deal(owner, n, g.marker(owner)); err != nil {
				return s, nil, err
			}
			continue
		}
		if s.Phase != "done" && s.Phase != "sheet" {
			n = (n/16)*16 + int64(seed[i]%16)
		}
		if err := s.deal(owner, n^16, g.marker(owner)); err != nil {
			return s, nil, err
		}
		changed = append(changed, "hand."+owner)
	}
	return s, changed, nil
}
