// Package testgame is a small three-seat game for exercising gate adapters.
package testgame

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"bge.invalid/engine/game"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/toolkit/secret"
	"bge.invalid/engine/wire"
)

type Game struct{ faults }

func Plugin() plugin.Game {
	return plugin.Game{ID: "TESTGAME", GateSetups: []wire.Config{Config()},
		Load: func(string) (game.Factory, error) { return Factory(), nil }}
}

func Config() wire.Config {
	return wire.Config{Scenario: "relay", Seats: []string{"A", "B", "C"}, Variants: wire.Fields{}}
}
func Versions() game.Versions {
	return game.Versions{
		Game: "TESTGAME", GameBuild: "relay-v1", ProviderBuild: "relay-provider-v1", Data: "relay-data-v1", Index: "relay-index-v1", Ledger: "relay-ledger-v1", Storage: "storage-v1", Canon: game.CanonVersion, RNG: game.RNGVersion,
	}
}
func Factory() game.Factory { return game.Bind[State](&Game{}, Versions(), "uncertified") }

func refs() wire.Refs { return wire.Refs{"TESTGAME:rules#1"} }
func invalid() error  { return errors.New("invalid transition") }

type Frame struct {
	Phase, Destination string
	Power              int64
	Units              []string
}
type State struct {
	Frame  `json:"Frame"`
	Parent *Frame
	Window game.Window
	Drafts [3]string
	Deal   json.RawMessage
	Score  int64
	hands  secret.Store
}
type move struct {
	Actor, Target string
	Power         int64
	Units         []string
	Roll          int64
	Cards         []int64
}

func (g *Game) Encode(s State) ([]byte, error) {
	var err error
	s.Deal, err = s.hands.Encode()
	if err != nil {
		return nil, err
	}
	b, err := wire.Canonical(s)
	if g.fault("encode") {
		b = append(b, ' ')
	}
	return b, err
}
func (*Game) Decode(b []byte) (State, error) {
	var s State
	if json.Unmarshal(b, &s) != nil || s.Phase == "" {
		return s, invalid()
	}
	var err error
	s.hands, err = secret.Decode(s.Deal)
	return s, err
}

func (g *Game) Setup(tx *game.Tx[State], c wire.Config) error {
	if !slices.Equal(c.Seats, Config().Seats) || c.Scenario != "relay" || len(c.Variants) != 0 {
		return game.Reject("INVALID_CONFIG", "scenario", refs())
	}
	m := move{}
	for range c.Seats {
		n, err := tx.Draw(32, refs())
		if err != nil {
			return err
		}
		m.Cards = append(m.Cards, n)
	}
	return emit(tx, "deal", m)
}
func emit(tx *game.Tx[State], kind string, m move) error {
	b, err := wire.Canonical(m)
	if err != nil {
		return err
	}
	f := game.Fact{Kind: kind, Ver: 1, RuleRef: refs(), Body: b}
	if m.Actor != "" {
		f.Audience = []string{m.Actor}
	}
	return tx.Emit(f)
}
func (s *State) open(phase, join string) error {
	s.Phase = phase
	w, err := game.Open(join, Config().Seats)
	s.Window = w
	return err
}
func (s *State) put(owner, id string, n int64, marker string) error {
	h, err := s.hands.Put(secret.Key{Owner: owner, ID: id}, wire.Fields{"card": marker + fmt.Sprintf("card.%s.%s.%02d", owner, id, n)})
	s.hands = h
	return err
}

func (s *State) deal(seat string, n int64, marker string) error {
	if n >= 16 {
		if err := s.put(seat, "reserve", n-16, marker); err != nil {
			return err
		}
	}
	return s.put(seat, "first", n%16, marker)
}
func (g *Game) Reduce(s State, f game.Fact) (State, error) {
	var m move
	if f.Ver != 1 || !slices.Equal(f.RuleRef, refs()) || json.Unmarshal(f.Body, &m) != nil {
		return s, invalid()
	}
	if f.Kind == "deal" && s.Phase == "" && len(m.Cards) == 3 {
		for i, seat := range Config().Seats {
			if err := s.deal(seat, m.Cards[i], g.marker(seat)); err != nil {
				return s, err
			}
		}
		err := s.open("plot", "ordered")
		return s, err
	}
	if !slices.Contains(s.Window.Eligible(), m.Actor) {
		return s, invalid()
	}
	i := slices.Index(Config().Seats, m.Actor)
	if s.Phase == "sheet" {
		switch f.Kind {
		case "draft.add":
			if s.Drafts[i] != "" || m.Target == "" {
				return s, invalid()
			}
			s.Drafts[i] = m.Target
			return s, nil
		case "draft.remove":
			if s.Drafts[i] == "" {
				return s, invalid()
			}
			s.Drafts[i] = ""
			return s, nil
		}
	}
	w, err := s.Window.Answer(m.Actor, f.Kind == "pass")
	if err != nil {
		return s, err
	}
	s.Window = w
	switch {
	case s.Phase == "plot" && f.Kind == "plot":
		s.Destination = m.Target
		s.Score += g.drift()
		err = s.open("launch", "ordered")
	case s.Phase == "launch" && f.Kind == "launch":
		s.Power = m.Power + m.Roll
		s.Units = m.Units
		// Suspend resolution, retaining the route and rolled strength.
		parent := s.Frame
		s.Parent = &parent
		s.Frame = Frame{}
		err = s.open("interrupt", "any")
	case s.Phase == "interrupt" && (f.Kind == "pass" || f.Kind == "block"):
		if len(w.Eligible()) == 0 {
			s.Frame = *s.Parent
			s.Parent = nil
			if f.Kind == "block" {
				s.Power--
			}
			err = s.open("resolve", "ordered")
		}
	case s.Phase == "resolve" && f.Kind == "resolve":
		s.Score += s.Power + int64(len(s.Units)) + m.Power
		err = s.open("sheet", "all")
	case s.Phase == "sheet" && f.Kind == "draft.seal" && s.Drafts[i] != "":
		if len(w.Eligible()) == 0 {
			for _, v := range s.Drafts {
				if v == "boost" {
					s.Score++
				}
			}
			s.Phase = "done"
		}
	default:
		return s, invalid()
	}
	return s, err
}

func (*Game) Decisions(s State, seat string) ([]game.Decision, error) {
	if !slices.Contains(s.Window.Eligible(), seat) {
		return nil, nil
	}
	item := s.Drafts[slices.Index(Config().Seats, seat)]
	tag := map[string]string{"plot": "strategic", "launch": "operational", "interrupt": "operational", "resolve": "forced", "sheet": "mechanical"}[s.Phase]
	return []game.Decision{{Key: s.Phase, Context: s.Phase + "." + item, Join: s.Window.Join, Tags: []string{tag}, RuleRef: refs(), Window: &s.Window}}, nil
}
func (*Game) Status(s State, _ string) (game.Status, error) {
	return game.Status{Where: []string{s.Phase}, Terminal: s.Phase == "done", Shared: "base." + strconv.FormatInt(s.Score, 10)}, nil
}
func (g *Game) Observe(s State, seat string) (wire.View, error) {
	v := wire.View{Zones: []wire.Zone{{ID: "hand", Kind: "private"}}}
	for _, p := range s.hands.Observe(seat) {
		g.alterView(s, seat, p.Fields)
		v.Entities = append(v.Entities, wire.Entity{ID: p.Key.ID, Kind: "card", At: "hand", Owner: &seat, Facets: p.Fields})
	}
	if d := s.Drafts[slices.Index(Config().Seats, seat)]; d != "" {
		v.Entities = append(v.Entities, wire.Entity{ID: "row", Kind: "entry", At: "hand", Owner: &seat, Facets: wire.Fields{"order": d}})
	}
	if s.Phase == "done" {
		v.Tracks = []wire.Track{{ID: "score", Min: 0, Max: 100, Value: s.Score}}
	}
	return v, nil
}
func (*Game) Redact(f game.Fact, seat string) (*wire.VisibleEvent, error) {
	var m move
	if json.Unmarshal(f.Body, &m) != nil || m.Actor != seat {
		return nil, invalid()
	}
	return &wire.VisibleEvent{Kind: f.Kind, RuleRef: refs(), Source: "engine", Fields: wire.Fields{"target": m.Target}}, nil
}
func (*Game) Allow(ns, k string, fields wire.Fields) bool {
	return ns == "event" && len(fields) == 1 && fields["target"] != nil || ns == "entity" && (k == "card" && fields["card"] != nil || k == "entry" && fields["order"] != nil)
}
