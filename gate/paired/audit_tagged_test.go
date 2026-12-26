//go:build bge_test

package paired

import (
	"bytes"
	"slices"
	"testing"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/gate/stream"
	"bge.invalid/engine/gate/testgame"
	"bge.invalid/engine/gate/trace/journal"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/wire"
)

func markedAdapter() gate.Adapter {
	g := testgame.Plugin()
	g.GatePrivacy = testgame.Markers
	g.GateSchedule = []plugin.SeedRange{{First: 1, Count: 200, Stride: 1, Creator: "C"}}
	return gate.Adapter{Game: g, Setups: g.GateSetups}
}

func TestCertifyForgedWalk(t *testing.T) {
	a := markedAdapter()
	s := Seed{Seed: 1}
	check, err := setupCheck(a, 0)
	must(t, err)
	p, err := collect(a, s, check, func(play.Event) {})
	must(t, err)
	raw, err := wire.Canonical(a.Setups[0])
	must(t, err)
	for _, kind := range []string{"witness", "restore", "unchanged", "pair", "replay", "missing"} {
		t.Run(kind, func(t *testing.T) {
			copy := p
			u := *p.Privacy
			copy.Privacy = &u
			u.Rows = slices.Clone(u.Rows)
			if kind == "missing" {
				copy.Privacy = nil
			}
			for i, r := range u.Rows {
				if r.Kind != kind {
					continue
				}
				switch kind {
				case "witness":
					u.Rows[i].A = nonce()
				case "unchanged":
					u.Rows[i].A = "sha256:" + nonce()
					u.Rows[i].B = u.Rows[i].A
				case "restore", "replay":
					u.Rows[i].Seq++
				case "pair":
					u.Rows = slices.Delete(u.Rows, i, i+1)
				}
				break
			}
			deny(t, copy.verify(a.Game.ID, string(raw), check))
		})
	}
}

func TestCertifyWalk(t *testing.T) {
	for _, a := range []gate.Adapter{adapter(), markedAdapter()} {
		t.Run(a.Game.ID, func(t *testing.T) {
			p, scope, err := CertificationPlan(a)
			must(t, err)
			cfg, err := wire.Canonical(a.Setups[0])
			must(t, err)
			m := Manifest{Plan: p, Scope: scope, Setups: []string{string(cfg)}}
			if !m.validChecks() {
				t.Fatal("invalid checks")
			}
			var buf bytes.Buffer
			must(t, walk(a, 0, p.Seeds[0], &buf, &p.Checks[0]))
			var term stream.Terminal
			payload, err := journal.Unpack(buf.Bytes(), &term)
			must(t, err)
			segment, _, err := m.unpackAudit(0, payload)
			must(t, err)
			if term.Seq < 2 || len(segment) == 0 {
				t.Fatal("empty")
			}
			_, _, err = m.unpackAudit(1, payload)
			deny(t, err)
			_, _, err = m.unpackAudit(0, segment)
			deny(t, err)
			if a.Game.ID == "TESTGAME" {
				p.Checks[0].Creator = "A"
				_, _, err = m.unpackAudit(0, payload)
				deny(t, err)
				p.Checks[0].Creator = "C"
				p.Checks[0].Partitions[0].Token = "missing"
				_, _, err = m.unpackAudit(0, payload)
				deny(t, err)
				p.Checks[0].Partitions = nil
				if m.validChecks() {
					t.Fatal("stripped inventory")
				}
			}
		})
	}
}

func TestCertifySchedule(t *testing.T) {
	a := markedAdapter()
	a.Setups = []wire.Config{testgame.Config(), testgame.Config()}
	a.Game.GateSchedule = []plugin.SeedRange{{First: 1, Count: 13, Stride: 1}, {First: 14, Count: 187, Stride: 1, Creator: "C"}}
	p, _, err := CertificationPlan(a)
	must(t, err)
	if len(p.Seeds) != 10000 || p.Prefix != 21 || p.Checks[1].Creator != "C" {
		t.Fatal("profile")
	}
	for i, s := range p.Seeds {
		if s.Seed != uint64(i+1) || (s.Setup == 0) != (i%200 < 13) {
			t.Fatal(i, s)
		}
	}
	a.Game.GateSchedule[1].First = 13
	_, _, err = CertificationPlan(a)
	deny(t, err)
	a.Game.GateSchedule = nil
	a.Game.GatePrivacy = nil
	_, _, err = CertificationPlan(a)
	deny(t, err)
}
