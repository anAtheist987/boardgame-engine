package draft_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/draft"
)

// A's ordered parent opens a child all window. Each player can bid 2 or 4
// up to twice, with a joint budget of 5. The parent resumes to publish the
// totals and pay once. Item IDs stay private even after publication.
type auction struct{}

type table struct {
	Phase   string
	Window  exec.Window
	Sheets  [2]draft.Sheet
	Credits [2]int64
}

func config() wire.Config {
	return wire.Config{Scenario: "pair", Seats: []string{"A", "B"}, Variants: wire.Fields{}}
}

func openTable(provider exec.Provider[table]) (exec.Engine, error) {
	pins := kernel.Versions{
		Game: "DEMO", GameBuild: "1", ProviderBuild: "1", Data: "1", Index: "1", Ledger: "1",
		Storage: "storage-v1", Canon: kernel.CanonVersion, RNG: kernel.RNGVersion,
	}
	return exec.Bind(provider, pins, "uncertified").Open("pair", config(), [32]byte{})
}

func (s table) own(seat string) draft.Sheet {
	return s.Sheets[slices.Index(config().Seats, seat)]
}

func (auction) Decisions(s table, seat string) ([]exec.Decision, error) {
	d := exec.Decision{Key: "parent", Context: s.Phase, Join: "ordered", Tags: []string{"forced"}, RuleRef: rules().RuleRef}
	switch s.Phase {
	case "collect", "publish":
		if seat == "A" {
			return []exec.Decision{d}, nil
		}
	case "draft":
		v, _ := s.own(seat).Observe(seat)
		if !v.Sealed {
			d.Key, d.Context, d.Join, d.Window = "bids", v.Basis, "all", &s.Window
			d.Tags = []string{"strategic"}
			return []exec.Decision{d}, nil
		}
	}
	return nil, nil
}

func (auction) Status(s table, seat string) (exec.Status, error) {
	return exec.Status{Where: []string{s.Phase}, Shared: s.Phase, Terminal: s.Phase == "paid"}, nil
}

func parentAction(kind string) wire.Action {
	return wire.Action{Kind: kind, Path: wire.Path{{Name: "kind", IDs: []string{kind}}}}
}

// A fresh private row ID per edit keeps the exact choice set small.
func offers(seat string, v draft.View) []wire.Action {
	if len(v.Items) >= 2 {
		return nil
	}
	_, ver, _ := strings.Cut(v.Basis, "@")
	id := "private." + seat + "." + ver
	return []wire.Action{bid(id, 2), bid(id, 4)}
}

func bidRules(seat string, v draft.View) draft.Rules {
	r := rules()
	r.Entry = func(id string, slots wire.Path) (string, *wire.Reject) {
		for _, a := range offers(seat, v) {
			if a.Path[1].IDs[0] == id && reflect.DeepEqual(a.Path[2:], slots) {
				return "bid", nil
			}
		}
		return "", &wire.Reject{Code: "BAD_ITEM", RuleRef: r.RuleRef}
	}
	r.Joint = func(rows []draft.Item) *wire.Reject {
		if len(rows) == 0 {
			return &wire.Reject{Code: "EMPTY_BID", RuleRef: r.RuleRef}
		}
		return rules().Joint(rows)
	}
	return r
}

func (auction) Expand(s table, seat, key, basis string, path wire.Path, cursor *string) (wire.ActionNode, error) {
	refs := rules().RuleRef
	if cursor != nil || len(path) != 0 {
		return wire.ActionNode{}, exec.Reject("BAD_PREFIX", "kind", refs)
	}
	actions := []wire.Action{parentAction(s.Phase)}
	if key == "bids" {
		v, _ := s.own(seat).Observe(seat)
		actions = offers(seat, v)
		for _, row := range v.Items {
			actions = append(actions, op("remove", row.ID))
		}
		if bidRules(seat, v).Joint(v.Items) == nil {
			actions = append(actions, op("seal", ""))
		}
	}
	total := int64(len(actions))
	node := wire.ActionNode{Slot: wire.Slot{Name: "kind", Kind: "enum", RuleRef: refs}, Completeness: "exact", Total: &total}
	for i, a := range actions {
		node.Options = append(node.Options, wire.Option{ID: fmt.Sprintf("choice%d", i), Label: a.Kind, Path: a.Path, Leaf: true})
	}
	return node, nil
}

func (auction) Setup(tx *exec.Tx[table], c wire.Config) error {
	if !reflect.DeepEqual(c, config()) {
		return exec.Reject("BAD_CONFIG", "", rules().RuleRef)
	}
	return tx.Emit(exec.Fact{Kind: "start", Ver: 1, RuleRef: rules().RuleRef, Body: json.RawMessage("{}")})
}

func (auction) Apply(tx *exec.Tx[table], seat, key string, action wire.Action) error {
	s := tx.Read()
	if key == "bids" {
		sheet := s.own(seat)
		v, _ := sheet.Observe(seat)
		return emitEdit(tx, sheet, seat, action, bidRules(seat, v))
	}
	refs := rules().RuleRef
	if key != "parent" || !reflect.DeepEqual(action, parentAction(s.Phase)) {
		return exec.Reject("BAD_CHOICE", "kind", refs)
	}
	f := exec.Fact{Kind: s.Phase, Ver: 1, RuleRef: refs, Audience: config().Seats, Body: json.RawMessage("{}")}
	if s.Phase == "collect" {
		if err := tx.Boundary(wire.Stop{Reason: "other-seat", RuleRef: refs}); err != nil {
			return err
		}
	} else {
		if err := tx.Boundary(wire.Stop{Reason: "hidden", RuleRef: refs}); err != nil {
			return err
		}
		body, err := wire.Canonical(s.totals())
		if err != nil {
			return err
		}
		f.Body = body
	}
	return tx.Emit(f)
}

type payout struct{ Bids [2]int64 }

func (s table) totals() (p payout) {
	for i, seat := range config().Seats {
		for _, slots := range s.Sheets[i].ObservePart(seat, "bid") {
			p.Bids[i] += *slots[0].Number
		}
	}
	return p
}

func matches(body []byte, value any) bool {
	b, err := wire.Canonical(value)
	return err == nil && bytes.Equal(body, b)
}

func (auction) Reduce(s table, f exec.Fact) (table, error) {
	bad := errors.New("invalid auction fact")
	seats := config().Seats
	if f.Ver != 1 || !slices.Equal(f.RuleRef, rules().RuleRef) {
		return s, bad
	}
	switch f.Kind {
	case "start":
		if s.Phase != "" || len(f.Audience) != 0 || string(f.Body) != "{}" {
			return s, bad
		}
		s.Phase, s.Credits = "collect", [2]int64{5, 5}
		for i, seat := range seats {
			sheet, err := draft.New(seat, "sheet@1")
			if err != nil {
				return s, err
			}
			s.Sheets[i] = sheet
		}
	case "collect":
		if s.Phase != "collect" || !slices.Equal(f.Audience, seats) || string(f.Body) != "{}" {
			return s, bad
		}
		w, err := exec.Open("all", seats)
		if err != nil {
			return s, err
		}
		s.Phase, s.Window = "draft", w
	case "edited":
		var e edited
		if s.Phase != "draft" || json.Unmarshal(f.Body, &e) != nil || !matches(f.Body, e) {
			return s, bad
		}
		c := e.Change
		i := slices.Index(seats, c.Owner)
		if i < 0 || !slices.Equal(f.Audience, []string{c.Owner}) || c.Sealed != (e.Window != nil) {
			return s, bad
		}
		sheet, err := s.Sheets[i].Reduce(c)
		if err != nil {
			return s, err
		}
		if c.Sealed {
			// Compare canonical progress because an empty Passed list can
			// be nil before the first checkpoint. Install the recorded window.
			expected, err := s.Window.Answer(c.Owner, false)
			if err != nil || !matches(f.Body, edited{Change: c, Window: &expected}) {
				return s, bad
			}
			s.Window = *e.Window
			if len(s.Window.Eligible()) == 0 {
				s.Phase = "publish"
			}
		}
		s.Sheets[i] = sheet
	case "publish":
		if s.Phase != "publish" || !slices.Equal(f.Audience, seats) {
			return s, bad
		}
		totals := s.totals()
		if !matches(f.Body, totals) {
			return s, bad
		}
		check := func(stop wire.Stop) error {
			if stop.Reason != "hidden" || !slices.Equal(stop.RuleRef, f.RuleRef) {
				return bad
			}
			return nil
		}
		for i, n := range totals.Bids {
			shown, err := s.Sheets[i].Reveal(check, f.RuleRef, "bid", seats)
			if err != nil || n < 1 || n > s.Credits[i] {
				return s, bad
			}
			s.Sheets[i] = shown
			s.Credits[i] -= n
		}
		s.Phase = "paid"
	default:
		return s, bad
	}
	return s, nil
}

func (auction) Observe(s table, seat string) (wire.View, error) {
	var out wire.View
	v, _ := s.own(seat).Observe(seat)
	for _, row := range v.Items {
		out.Panels = append(out.Panels, wire.Panel{ID: row.ID, Widget: "row", Props: wire.Fields{"bid": *row.Slots[0].Number}})
	}
	for i, id := range config().Seats {
		out.Tracks = append(out.Tracks, wire.Track{ID: id, Value: s.Credits[i], Max: 5})
	}
	return out, nil
}

func (auction) Redact(f exec.Fact, seat string) (*wire.VisibleEvent, error) {
	if !slices.Contains(f.Audience, seat) {
		return nil, nil
	}
	v := &wire.VisibleEvent{Kind: f.Kind, Source: "engine", RuleRef: f.RuleRef, Fields: wire.Fields{}}
	if f.Kind == "publish" {
		var p payout
		if err := json.Unmarshal(f.Body, &p); err != nil {
			return nil, err
		}
		v.Fields = wire.Fields{"A": p.Bids[0], "B": p.Bids[1]}
	}
	return v, nil
}

func (auction) Allow(ns, kind string, fields wire.Fields) bool {
	if ns == "panel" && kind == "row" {
		_, ok := fields["bid"].(int64)
		return ok && len(fields) == 1
	}
	if ns != "event" {
		return false
	}
	if kind == "publish" {
		_, a := fields["A"].(int64)
		_, b := fields["B"].(int64)
		return a && b && len(fields) == 2
	}
	return (kind == "collect" || kind == "edited") && len(fields) == 0
}

type savedTable struct {
	Version int
	Phase   string
	Window  exec.Window
	Sheets  [2]json.RawMessage
	Credits [2]int64
}

func (auction) Encode(s table) ([]byte, error) {
	saved := savedTable{Version: 1, Phase: s.Phase, Window: s.Window, Credits: s.Credits}
	for i, sheet := range s.Sheets {
		b, err := sheet.Encode()
		if err != nil {
			return nil, err
		}
		saved.Sheets[i] = b
	}
	return wire.Canonical(saved)
}

func (auction) Decode(b []byte) (table, error) {
	var saved savedTable
	if json.Unmarshal(b, &saved) != nil || saved.Version != 1 || !matches(b, saved) {
		return table{}, errors.New("invalid auction checkpoint")
	}
	s := table{Phase: saved.Phase, Window: saved.Window, Credits: saved.Credits}
	for i, raw := range saved.Sheets {
		sheet, err := draft.Decode(raw)
		if err != nil {
			return table{}, err
		}
		s.Sheets[i] = sheet
	}
	return s, nil
}
