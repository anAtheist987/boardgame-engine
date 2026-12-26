package table

import "bge.invalid/engine/kernel/wire"

// CostSource selects an integer preview event field. Sum amounts, or
// supply Track for the decrease from a visible balance to its new value.
type CostSource struct {
	Unit, Event, Field, Track string
	Free                      bool // explicit trusted declaration of a costless action
}

// Cost is for the visible prefix alone. Missing evidence is not zero.
type Cost struct {
	Known  bool
	Unit   string
	Amount int64
}

func (src CostSource) Valid() bool {
	if src.Free {
		return src == (CostSource{Free: true})
	}
	return wire.ValidID(src.Unit) && wire.ValidID(src.Event) && wire.ValidID(src.Field) &&
		(src.Track == "" || wire.ValidID(src.Track))
}

// Project computes exactly the cost that the client and host must agree on.
func (src CostSource) Project(view wire.View, preview wire.PreviewData) Cost {
	if !src.Valid() {
		return Cost{}
	}
	if src.Free {
		return Cost{Known: true}
	}
	unknown := Cost{Unit: src.Unit}
	var balance int64
	if src.Track != "" {
		found := false
		for _, track := range view.Tracks {
			if track.ID == src.Track {
				if found {
					return unknown
				}
				balance, found = track.Value, true
			}
		}
		if !found {
			return unknown
		}
	}
	cost := unknown
	for _, event := range preview.Events {
		if event.Kind != src.Event {
			continue
		}
		amount, ok := integer(event.Fields[src.Field])
		if !ok || amount < -wire.MaxInt || amount > wire.MaxInt {
			return unknown
		}
		if src.Track != "" {
			amount, balance = balance-amount, amount
		}
		if amount < 0 || amount > wire.MaxInt-cost.Amount {
			return unknown
		}
		cost.Known = true
		cost.Amount += amount
	}
	return cost
}
