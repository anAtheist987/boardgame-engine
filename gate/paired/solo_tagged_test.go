//go:build bge_test

package paired

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/gate/testgame"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/wire"
)

// One real human and a hidden rule actor. Only the first frontier has an
// alternative. There is deliberately no projection for the rule actor.
type soloState struct {
	Phase  int
	Hidden bool
}
type soloProvider struct{ marked bool }

func (soloProvider) Encode(s soloState) ([]byte, error)                 { return wire.Canonical(s) }
func (soloProvider) Decode(b []byte) (s soloState, err error)           { err = json.Unmarshal(b, &s); return }
func (soloProvider) Allow(string, string, wire.Fields) bool             { return true }
func (soloProvider) Reduce(s soloState, _ game.Fact) (soloState, error) { s.Phase++; return s, nil }
func soloFact(kind string) game.Fact {
	return game.Fact{Kind: kind, Ver: 1, RuleRef: wire.Refs{"SOLO:rules#1"}, Audience: []string{"A"}, Body: []byte("{}")}
}
func (soloProvider) Setup(tx *game.Tx[soloState], c wire.Config) error {
	return tx.Emit(soloFact("opened"))
}
func (soloProvider) Apply(tx *game.Tx[soloState], seat, key string, a wire.Action) error {
	if a.Kind != "finish" || len(a.Path) != 1 {
		return game.Reject("ILLEGAL_ACTION", "kind", wire.Refs{"SOLO:rules#1"})
	}
	return tx.Emit(soloFact("finished"))
}
func (soloProvider) Decisions(s soloState, seat string) ([]game.Decision, error) {
	if s.Phase != 1 {
		return nil, nil
	}
	return []game.Decision{{Key: "finish", Context: "open", Join: "ordered", Tags: []string{"forced"}, RuleRef: wire.Refs{"SOLO:rules#1"}}}, nil
}
func (soloProvider) Status(s soloState, _ string) (game.Status, error) {
	if s.Phase == 2 {
		return game.Status{Terminal: true}, nil
	}
	return game.Status{Where: []string{"open"}}, nil
}
func (soloProvider) Expand(s soloState, seat, key, context string, p wire.Path, cursor *string) (wire.ActionNode, error) {
	if len(p) != 0 {
		return wire.ActionNode{}, game.Reject("ILLEGAL_PREFIX", "kind", wire.Refs{"SOLO:rules#1"})
	}
	if cursor != nil {
		return wire.ActionNode{}, game.Reject("BAD_CURSOR", "", wire.Refs{"BGE:wire#cursor"})
	}
	n := wire.Nat(1)
	return wire.ActionNode{Slot: wire.Slot{Name: "kind", Kind: "enum", RuleRef: wire.Refs{"SOLO:rules#1"}}, Options: []wire.Option{{ID: "finish", Label: "Finish", Leaf: true, Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}}}, Total: &n, Completeness: "exact"}, nil
}
func (soloProvider) Redact(f game.Fact, seat string) (*wire.VisibleEvent, error) {
	return &wire.VisibleEvent{Kind: f.Kind, Source: "engine", RuleRef: f.RuleRef, Fields: wire.Fields{}}, nil
}
func (p soloProvider) Observe(s soloState, seat string) (wire.View, error) {
	if seat != "A" {
		return wire.View{}, errors.New("invented observer")
	}
	v := wire.View{}
	if p.marked && s.Phase == 1 {
		v.Zones = []wire.Zone{{ID: "hand", Kind: "private"}}
		v.Entities = []wire.Entity{{ID: "item", At: "hand", Kind: "card", Owner: &seat, Facets: wire.Fields{"token": "solo_marker"}}}
	}
	return v, nil
}
func (soloProvider) TestResample(s soloState, observer string, _ [32]byte) (soloState, []string, error) {
	if observer != "A" {
		return s, nil, errors.New("invented observer")
	}
	if s.Phase == 1 {
		s.Hidden = !s.Hidden
		return s, []string{"plots:rival_1"}, nil
	}
	return s, nil, nil
}

// Hide the optional sampler while retaining a valid ordinary provider.
type noSampler struct{ game.Provider[soloState] }

func TestSoloMissingEvidence(t *testing.T) {
	for _, fault := range []string{"missing sampler", "unmarked", "unregistered", "empty inventory", "duplicate actor", "seat collision"} {
		t.Run(fault, func(t *testing.T) {
			a := soloAdapter()
			original := a.Game.GatePrivacy
			switch fault {
			case "unregistered":
				a.Game.GatePrivacy = nil
			case "duplicate actor":
				a.Game.GateDisclosures = func(wire.Config) []string { return []string{"plots:rival_1", "plots:rival_1"} }
			case "seat collision":
				a.Game.GateDisclosures = func(wire.Config) []string { return []string{"hand:A"} }
			default:
				a.Game.GatePrivacy = func(cfg wire.Config) (plugin.GateMarkers, error) {
					m, err := original(cfg)
					switch fault {
					case "missing sampler":
						m.Load = func(string) (game.Factory, error) {
							v := testgame.Versions()
							v.Game = "SOLO"
							return game.Bind[soloState](noSampler{soloProvider{true}}, v, "uncertified"), nil
						}
					case "unmarked":
						m.Load = a.Game.Load
					case "empty inventory":
						m.Partitions = nil
					}
					return m, err
				}
			}
			c, err := setupCheck(a, 0)
			if err == nil {
				_, err = collect(a, Seed{}, c, func(play.Event) {})
			}
			deny(t, err)
		})
	}
}

func soloAdapter() gate.Adapter {
	v := testgame.Versions()
	v.Game = "SOLO"
	loader := func(marked bool) func(string) (game.Factory, error) {
		return func(string) (game.Factory, error) {
			return game.Bind[soloState](soloProvider{marked}, v, "uncertified"), nil
		}
	}
	g := plugin.Game{ID: v.Game, Load: loader(false)}
	g.GatePrivacy = func(wire.Config) (plugin.GateMarkers, error) {
		return plugin.GateMarkers{Partitions: []plugin.GatePartition{{Owner: "A", Label: "hand:A", Token: "solo_marker"}}, Load: loader(true)}, nil
	}
	g.GateDisclosures = func(wire.Config) []string { return []string{"plots:rival_1", "plots:rival_2"} }
	return gate.Adapter{Game: g, Setups: []wire.Config{{Scenario: "single", Seats: []string{"A"}, Variants: wire.Fields{}}}}
}

func TestSoloDisclosure(t *testing.T) {
	a := soloAdapter()
	plan, inv, err := CertificationPlan(a)
	must(t, err)
	cfg, err := wire.Canonical(a.Setups[0])
	must(t, err)
	m := Manifest{Plan: plan, Scope: inv, Setups: []string{string(cfg)}}
	if !m.validChecks() {
		t.Fatal("solo rejected")
	}
	c := plan.Checks[0]
	proof, err := collect(a, Seed{}, c, func(play.Event) {})
	must(t, err)
	var changed, unchanged int
	for _, r := range proof.Privacy.Rows {
		if r.Seat != "" && r.Seat != "A" {
			t.Fatal("invented seat")
		}
		if r.Kind == "world" && r.Label == "unchanged" {
			unchanged++
		}
		if r.Kind == "change" && r.Label == "plots:rival_1" {
			changed++
		}
	}
	if changed != 1 || unchanged != 1 {
		t.Fatal("lost frontier")
	}
	for _, role := range []string{"world", "change", "pair"} {
		damaged := proof
		u := *proof.Privacy
		damaged.Privacy = &u
		u.Rows = slices.DeleteFunc(slices.Clone(u.Rows), func(r evidence.Row) bool { return r.Kind == role })
		deny(t, damaged.verify(a.Game.ID, string(cfg), c))
	}
	var buf bytes.Buffer
	must(t, walk(a, 0, Seed{}, &buf, &c))
	bad := c
	bad.Disclosures = []string{"plots:rival_2"}
	deny(t, proof.verify(a.Game.ID, string(cfg), bad))
	bad = c
	bad.Review = false
	deny(t, proof.verify(a.Game.ID, string(cfg), bad))
	a.Game.GateDisclosures = nil
	_, _, err = CertificationPlan(a)
	deny(t, err)

	r := Review{Manifest: m, Receipt: nonce()}
	good := Verdict{Manifest: hash(m), Receipt: r.Receipt, Status: "pass", Mutations: []Mutation{{"leak", true, true, nonce()}}, Privacy: []PrivacyReview{
		{0, "A", "plots:rival_1", "witnessed", nonce(), ""},
		{0, "A", "plots:rival_2", "no-alternative", nonce(), "no second rival deal on the audited paths"},
	}}
	_, err = r.approve(&fakeReviewer{verdict: good})
	must(t, err)
	for _, fault := range []string{"missing", "unavailable", "no witness", "no reason", "wrong observer", "wrong setup", "no proof", "repeated proof", "wrong label"} {
		t.Run(fault, func(t *testing.T) {
			v := good
			v.Privacy = slices.Clone(good.Privacy)
			switch fault {
			case "missing":
				v.Privacy = v.Privacy[:1]
			case "unavailable":
				v.Privacy[1].Status = "unavailable"
			case "no witness":
				v.Privacy[0].Status = "no-alternative"
				v.Privacy[0].Reason = "not tested"
			case "no reason":
				v.Privacy[1].Reason = ""
			case "wrong observer":
				v.Privacy[0].Observer = "rival_1"
			case "wrong setup":
				v.Privacy[0].Setup = 1
			case "no proof":
				v.Privacy[0].Evidence = ""
			case "repeated proof":
				v.Privacy[0].Evidence = v.Privacy[1].Evidence
			case "wrong label":
				v.Privacy[0].Label = "hand:A"
			}
			_, err := r.approve(&fakeReviewer{verdict: v})
			deny(t, err)
		})
	}
}
