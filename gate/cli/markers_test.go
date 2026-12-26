//go:build bge_test

package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/game"
	"bge.invalid/engine/gate/testgame"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/wire"
)

func TestCertifyCatalog(t *testing.T) {
	for _, tc := range []struct{ id, want string }{{"DEMO", "10000"}, {"TESTGAME", "GatePrivacy"}, {"testgame", "exact game ID"}} {
		var out bytes.Buffer
		if code := Run([]string{"certify", "--game", tc.id}, &out, "", demo.Game(), testgame.Plugin()); code != 2 || !strings.Contains(out.String(), tc.want) {
			t.Fatal(tc.id, &out)
		}
	}
}

type secondSetup struct{ *testgame.Game }

func (g secondSetup) Setup(tx *game.Tx[testgame.State], cfg wire.Config) error {
	cfg.Variants = wire.Fields{}
	return g.Game.Setup(tx, cfg)
}

func TestSetupMarkers(t *testing.T) {
	g := testgame.Plugin()
	other := testgame.Config()
	other.Variants["profile"] = "second"
	g.GateSetups = append(g.GateSetups, other)
	g.GateSchedule = []plugin.SeedRange{{First: 0, Count: 1, Stride: 1}, {First: 1, Count: 1, Stride: 1, Creator: "C"}}
	g.GatePrivacy = func(c wire.Config) (plugin.GateMarkers, error) {
		m, e := testgame.Markers(c)
		if c.Variants["profile"] == "second" {
			m.Load = func(string) (game.Factory, error) {
				return game.Bind[testgame.State](secondSetup{testgame.Marked("")}, testgame.Versions(), "uncertified"), nil
			}
			m.Partitions[0], m.Partitions[1] = m.Partitions[1], m.Partitions[0]
		}
		return m, e
	}
	dir := filepath.Join(t.TempDir(), "privacy")
	var out bytes.Buffer
	if Run([]string{"privacy", "--game", g.ID, "--out", dir}, &out, "", g) != 0 || strings.Count(out.String(), "privacy pass") != 2 {
		t.Fatal(&out)
	}
	second := filepath.Join(dir, "setup-1")
	if Run([]string{"judge", second}, &out, "", g) != 0 {
		t.Fatal(&out)
	}
	g.GatePrivacy = testgame.Markers
	if Run([]string{"judge", second}, &out, "", g) == 0 {
		t.Fatal("accepted another setup's inventory")
	}
	for _, fault := range []string{"unmarked", "duplicate", "owner", "pins", "loader"} {
		t.Run(fault, func(t *testing.T) {
			g.GatePrivacy = func(c wire.Config) (plugin.GateMarkers, error) {
				m, e := testgame.Markers(c)
				switch fault {
				case "unmarked":
					m.Partitions = nil
				case "duplicate":
					m.Partitions[0].Token = m.Partitions[1].Token
				case "owner":
					m.Partitions[0].Owner = "other"
				case "pins":
					m.Load = func(string) (game.Factory, error) { f := testgame.Factory(); f.Versions.Data = "other"; return f, nil }
				case "loader":
					m.Load = nil
				}
				return m, e
			}
			if Run([]string{"privacy", "--game", g.ID, "--out", filepath.Join(t.TempDir(), "p")}, &out, "", g) == 0 {
				t.Fatal("invalid registration")
			}
		})
	}
}
