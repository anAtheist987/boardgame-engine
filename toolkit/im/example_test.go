package im_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"bge.invalid/engine/wire"
	"bge.invalid/engine/toolkit/im"
	"bge.invalid/engine/toolkit/secret"
)

type cardID string
type player struct {
	hand, deck, discard im.Vec[cardID]
	resources           im.Map[string, int]
}
type effect struct {
	Seat int
	Card cardID
}
type frame struct{ Active int }
type state struct {
	players im.Vec[player]
	private secret.Store
	pending im.Vec[effect]
	window  im.Opt[frame]
}

// Reduce a recorded play, replacing only the changed values. The caller
// checked legality before emitting the fact.
func (s state) reducePlay(seat, index int) state {
	p := s.players.At(seat)
	card := p.hand.At(index)
	p.hand = p.hand.Delete(index)
	p.discard = p.discard.Append(card)
	energy, _ := p.resources.Get("energy")
	p.resources = p.resources.Put("energy", energy-1)
	s.players = s.players.Set(seat, p)
	s.pending = s.pending.Append(effect{seat, card})
	s.window = im.Some(frame{Active: seat})
	return s
}

// The private checkpoint is a separate DTO. Do not project it to a seat.
type playerSnapshot struct {
	Hand, Deck, Discard []cardID
	Resources           map[string]int
}
type snapshot struct {
	Players []playerSnapshot
	Private json.RawMessage
	Pending []effect
	Window  *frame
}

func (s state) Encode() ([]byte, error) {
	raw, err := s.private.Encode()
	if err != nil {
		return nil, err
	}
	x := snapshot{Private: raw, Pending: s.pending.Slice()}
	for _, p := range s.players.All() {
		resources := make(map[string]int, p.resources.Len())
		for k, v := range p.resources.All() {
			resources[k] = v
		}
		x.Players = append(x.Players, playerSnapshot{p.hand.Slice(), p.deck.Slice(), p.discard.Slice(), resources})
	}
	if f, ok := s.window.Get(); ok {
		x.Window = &f
	}
	return wire.Canonical(x)
}

func decode(data []byte) (state, error) {
	var x snapshot
	if err := json.Unmarshal(data, &x); err != nil {
		return state{}, err
	}
	private, err := secret.Decode(x.Private)
	if err != nil {
		return state{}, err
	}
	players := make([]player, len(x.Players))
	for i, p := range x.Players {
		players[i] = player{im.VecFrom(p.Hand), im.VecFrom(p.Deck), im.VecFrom(p.Discard), im.MapFrom(p.Resources)}
	}
	s := state{players: im.VecFrom(players), private: private, pending: im.VecFrom(x.Pending)}
	if x.Window != nil {
		s.window = im.Some(*x.Window)
	}
	canonical, err := s.Encode()
	if err != nil || !bytes.Equal(data, canonical) {
		return state{}, errors.New("invalid checkpoint")
	}
	// A full game also validates its catalog and state invariants here.
	return s, nil
}

func ExampleProofOf() {
	if err := im.ProofOf[state](); err != nil {
		panic(err)
	}
	private, err := (secret.Store{}).Put(secret.Key{Owner: "A", ID: "goal"}, wire.Fields{"target": 3})
	if err != nil {
		panic(err)
	}
	p := player{hand: im.VecOf[cardID]("scout", "guard"), deck: im.VecOf[cardID]("torch"), resources: im.MapFrom(map[string]int{"energy": 2})}
	initial := state{players: im.VecOf(p, p), private: private}
	played := initial.reducePlay(0, 1)
	for _, s := range []state{initial, played} {
		raw, err := s.Encode()
		if err != nil {
			panic(err)
		}
		restored, err := decode(raw)
		if err != nil {
			panic(err)
		}
		_, active := restored.window.Get()
		fmt.Println(restored.players.At(0).hand.Len(), restored.pending.Len(), active)
	}
	fmt.Println(initial.players.At(0).hand.Len(), played.players.At(1).hand.Len())
	// Output:
	// 2 0 false
	// 1 1 true
	// 2 2
}
