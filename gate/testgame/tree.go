package testgame

import (
	"fmt"
	"slices"

	"bge.invalid/engine/game"
	"bge.invalid/engine/toolkit/actiontree"
	"bge.invalid/engine/toolkit/secret"
	"bge.invalid/engine/wire"
)

func choices(name, kind string, ids ...string) *actiontree.Branch {
	b := &actiontree.Branch{Slot: wire.Slot{Name: name, Kind: kind, RuleRef: refs()}}
	for _, id := range ids {
		b.Choices = append(b.Choices, actiontree.Choice{ID: id, Label: id})
	}
	return b
}

func tree(s State, seat, basis string) actiontree.Tree {
	return actiontree.Tree{Seat: seat, Basis: basis, Order: "v1", Next: func(p wire.Path) (*actiontree.Branch, *wire.Reject) {
		if len(p) == 0 {
			switch s.Phase {
			case "interrupt":
				return choices("kind", "enum", "pass", "block"), nil
			case "sheet":
				if s.Drafts[slices.Index(Config().Seats, seat)] == "" {
					return choices("kind", "enum", "draft.add"), nil
				}
				return choices("kind", "enum", "draft.remove", "draft.seal"), nil
			default:
				return choices("kind", "enum", s.Phase), nil
			}
		}
		switch p[0].IDs[0] {
		case "plot":
			if len(p) == 1 {
				return &actiontree.Branch{Slot: wire.Slot{Name: "route", Kind: "space", RuleRef: refs()}, Count: 35, At: func(i int) actiontree.Choice {
					id := fmt.Sprintf("r%02d", i)
					return actiontree.Choice{ID: id, Label: id}
				}}, nil
			}
		case "launch":
			lo, hi, step := int64(1), int64(5), int64(2)
			switch len(p) {
			case 1:
				return choices("leader", "entity", "first"), nil
			case 2:
				return &actiontree.Branch{Slot: wire.Slot{Name: "power", Kind: "int", Min: &lo, Max: &hi, Step: &step, RuleRef: refs()}}, nil
			case 3:
				hi = 2
				b := choices("units", "subset", "red", "blue", "green")
				b.Slot.Min = &lo
				b.Slot.Max = &hi
				return b, nil
			}
		case "draft.add", "draft.remove":
			if len(p) == 1 {
				return choices("itemId", "enum", "row"), nil
			}
			if len(p) == 2 && p[0].IDs[0] == "draft.add" {
				return choices("order", "enum", "boost", "hold"), nil
			}
		}
		return nil, nil
	}}
}
func denied(r *wire.Reject) error {
	slot := ""
	if r.Slot != nil {
		slot = *r.Slot
	}
	return game.Reject(r.Code, slot, r.RuleRef)
}
func (g *Game) Expand(s State, seat, key, basis string, p wire.Path, c *string) (wire.ActionNode, error) {
	n, r := tree(s, seat, basis).Expand(seat, basis, p, c)
	if r != nil {
		return n, denied(r)
	}
	if n.Completeness == "paged" {
		g.alterPage(s, seat, c, &n)
	}
	return n, nil
}

func (g *Game) Apply(tx *game.Tx[State], seat, key string, a wire.Action) error {
	s := tx.Read()
	if r := tree(s, seat, "p1@1").Validate(seat, "p1@1", a); r != nil {
		if !g.fault("extra") || key != "plot" {
			return denied(r)
		}
		a = wire.Action{Kind: "plot", Path: wire.Path{{Name: "kind", IDs: []string{"plot"}}, {Name: "route", IDs: []string{"r00"}}}}
	}
	m := move{Actor: seat}
	switch a.Kind {
	case "plot":
		m.Target = a.Path[1].IDs[0]
		if g.fault("reject") && m.Target == "r34" {
			return game.Reject("BLOCKED", "route", refs())
		}
		m.Target = g.previewTarget(m.Target)
	case "launch":
		m.Power = *a.Path[2].Number
		m.Units = a.Path[3].IDs
		n, err := tx.Draw(6, refs())
		if err != nil && !g.fault("draw") {
			return err
		}
		m.Roll = n
	case "resolve":
		card, ok, err := s.hands.Read(tx.Boundary, refs(), secret.Key{Owner: "B", ID: "first"})
		if err != nil {
			return err
		}
		if !ok {
			return invalid()
		}
		id := card.Fields["card"].(string)
		m.Power = int64(id[len(id)-1] - '0')
	case "draft.add":
		m.Target = a.Path[2].IDs[0]
		return emit(tx, a.Kind, m)
	case "draft.remove":
		return emit(tx, a.Kind, m)
	}
	if _, err := tx.Join(a.Kind == "pass"); err != nil {
		return err
	}
	return emit(tx, a.Kind, m)
}
