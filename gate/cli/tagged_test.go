//go:build bge_test

package cli

import (
	"slices"
	"testing"

	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/judge"
	"bge.invalid/engine/wire"
)

func TestTagged(t *testing.T) {
	for _, game := range []string{"DEMO", "TESTGAME"} {
		check(t, game, "invariants", "", "pass", "")
	}
	check(t, "TESTGAME", "privacy", "", "pass", "")
}
func TestMutants(t *testing.T) {
	for _, tc := range []struct{ gate, variant, why string }{
		{"privacy", "view", "canary"}, {"privacy", "label", "canary"}, {"privacy", "total", "differential"},
		{"invariants", "reject", "offered-rejected"}, {"invariants", "extra", "unlisted"}, {"invariants", "reduce", "replay"},
		{"conformance", "prefix", "preview-prefix"}, {"invariants", "draw", "preview-boundary"}, {"conformance", "encode", "encode"},
	} {
		t.Run(tc.variant, func(t *testing.T) { check(t, "TESTGAME", tc.gate, tc.variant, "fail", tc.why) })
	}
}
func TestMissingProbes(t *testing.T) {
	a, _ := lookup("TESTGAME")
	id, _ := evidence.Self()
	c, _ := wire.Canonical(a.Setups[0])
	p := evidence.Plan{Format: "gate-v1", Producer: id, Gate: "privacy", Pins: testPins(t, a), Configs: []string{string(c)}, Tapes: []string{"seeded"}, Seeds: []uint64{0}, Partitions: partitions("TESTGAME")}
	original := capture(a, p, 0, 0)
	for _, tc := range []struct{ kind, why string }{{"witness", "witness-missing"}, {"pair", "probe-coverage"}, {"world", "world"}, {"draws", "probe-coverage"}, {"repeat", "probe-tape"}} {
		t.Run(tc.kind, func(t *testing.T) {
			u := original
			u.Rows = slices.Clone(u.Rows)
			for i, r := range u.Rows {
				if r.Kind == tc.kind {
					if tc.kind == "world" {
						u.Rows[i].B = r.A
					} else {
						u.Rows = slices.Delete(u.Rows, i, i+1)
					}
					break
				}
			}
			expectCategory(t, p, u, tc.why)
		})
	}
}

func TestPrivacyInventory(t *testing.T) {
	dir, pin := bundle(t, "TESTGAME", "privacy", "", 1)
	pin.Plan = "" // local trust must bind the full marker list on its own
	want := pin.Partitions["TESTGAME"]
	if len(want) != 3 {
		t.Fatal("missing local partition inventory")
	}
	for _, bad := range [][]judge.Partition{nil, want[:2], slices.Clone(want)} {
		if len(bad) == 3 {
			bad[2].Token = ""
		}
		pin.Partitions["TESTGAME"] = bad
		if _, err := judge.Verify(dir, pin); err == nil {
			t.Fatal("accepted partial or unmarked inventory")
		}
	}
}
