package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/judge"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/gate/testgame"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/wire"
)

func TestSeedSchedule(t *testing.T) {
	if defaultFastSeeds != 200 {
		t.Fatal("wrong fast tier")
	}
	a := gate.Adapter{Game: testgame.Plugin(), Setups: []wire.Config{testgame.Config(), testgame.Config()}}
	groups, err := schedule(a, 5)
	if err != nil || !reflect.DeepEqual(groups, [][]uint64{{0, 2, 4}, {1, 3}}) {
		t.Fatal(groups, err)
	}
	a.Game.GateSchedule = []plugin.SeedRange{{First: 1, Count: 3, Stride: 1, Creator: "B"}, {First: 4, Count: 2, Stride: 1}}
	groups, err = schedule(a, 4)
	if err != nil || !reflect.DeepEqual(groups, [][]uint64{{1, 2, 3}, {4}}) {
		t.Fatal(groups, err)
	}
	var first wire.Request
	play.Run(a, 0, 1, play.Options{Observe: func(e play.Event) {
		if e.Role == "new" {
			first = e.Request
		}
	}})
	if first.Seat != "B" || first.Config.Seats[0] != "A" {
		t.Fatal("lost creator or changed roster")
	}
	for _, n := range []int{0, -1, 6, maxSeeds + 1} {
		if _, err := schedule(a, n); err == nil {
			t.Fatal("accepted budget", n)
		}
	}
	for _, r := range []plugin.SeedRange{
		{First: 3, Count: 2, Stride: 1},
		{First: 4, Count: 2, Stride: 0},
		{First: 4, Count: 2, Stride: 1, Creator: "absent"},
	} {
		a.Game.GateSchedule[1] = r
		if _, err := schedule(a, 5); err == nil {
			t.Fatal("accepted bad inventory", r)
		}
	}
}

func TestCreatorPlan(t *testing.T) {
	a, _ := lookup("TESTGAME")
	a.Setups = append(a.Setups, testgame.Config())
	a.Game.GateSchedule = []plugin.SeedRange{{Creator: "A"}, {Creator: "C"}}
	id, err := evidence.Self()
	if err != nil {
		t.Fatal(err)
	}
	for _, override := range []bool{true, false} {
		if !override {
			a.Game.GateSchedule[1].Creator = ""
		}
		dir := filepath.Join(t.TempDir(), "creator")
		h, err := launch(a, "conformance", "", 1, dir)
		if err != nil {
			t.Fatal(err)
		}
		pin := trust(id)
		pin.Plan = h
		if v, err := judge.Verify(dir, pin); err != nil || v.Status != "pass" || v.Units != 2 {
			t.Fatal(v, err)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "plan.json"))
		var p evidence.Plan
		if err != nil || json.Unmarshal(raw, &p) != nil {
			t.Fatal("plan missing")
		}
		if !override {
			if bytes.Contains(raw, []byte("Creators")) {
				t.Fatal("default creator changed evidence")
			}
			continue
		}
		if len(p.Creators) != 1 || p.Creators[1] != "C" {
			t.Fatal("missing or redundant creator")
		}
		// Seal a valid plan with a different, still seated creator than
		// the observed new request. A hash check alone would accept it.
		p.Configs, p.Tapes = p.Configs[:1], p.Tapes[:1]
		p.Creators = map[int]string{0: "B"}
		expectCategory(t, p, capture(a, p, 0, 0), "creator")
	}
}

func TestFastProfile(t *testing.T) {
	demoGame := demo.Game()
	a := gate.Adapter{Game: demoGame, Setups: demoGame.GateSetups, Limits: gate.Limits{Decisions: 3000, Breadth: 987, FastSeeds: 2}}
	for _, tc := range []struct {
		extra []string
		count int
	}{{nil, 2}, {[]string{"--seeds", "1"}, 1}} {
		dir := filepath.Join(t.TempDir(), "bundle")
		var out bytes.Buffer
		code := Run(append([]string{"fast", "--game", "DEMO", "--out", dir}, tc.extra...), &out, "", a.Registration())
		if !strings.Contains(out.String(), "state-imports not-checked") {
			t.Fatal("missing source credited", &out)
		}
		if !strings.Contains(out.String(), "privacy not-applicable\n") || strings.Contains(out.String(), "resampling unavailable") {
			t.Fatal("ambiguous empty privacy inventory", &out)
		}
		if (len(partitions("TESTGAME")) > 0 && code != 0) || (len(partitions("TESTGAME")) == 0 && (code != 1 || !strings.Contains(out.String(), "unavailable"))) {
			t.Fatalf("unexpected fast result %d %s", code, &out)
		}
		for _, kind := range []string{"conformance", "invariants", "privacy"} {
			b, err := os.ReadFile(filepath.Join(dir, kind, "plan.json"))
			var p evidence.Plan
			if err != nil || json.Unmarshal(b, &p) != nil || p.Limits != [2]int{2000, 987} || len(p.Seeds) != tc.count {
				t.Fatal("wrong plan", kind, err)
			}
		}
	}
	for _, n := range []string{"0", "-1", "100001"} {
		var out bytes.Buffer
		if Run([]string{"fast", "--game", "DEMO", "--seeds", n}, &out, "", demoGame) != 2 {
			t.Fatal("accepted invalid --seeds", n)
		}
	}
}

func TestFastStateImports(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct{ src, want string }{
		{"package state", "pass"},
		{"//go:build inactive\n\npackage state; import _ \"unsafe\"", "fail"},
	} {
		if err := os.WriteFile(filepath.Join(root, "state.go"), []byte(tc.src), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		code := Run([]string{"fast", "--game", "DEMO", "--seeds", "1", "--source", root, "--out", filepath.Join(t.TempDir(), "bundle")}, &out, "", demo.Game())
		want := 1
		if tc.want == "pass" && len(partitions("TESTGAME")) > 0 {
			want = 0
		}
		if code != want || !strings.Contains(out.String(), "state-imports "+tc.want) {
			t.Fatalf("unexpected source result %d %s", code, &out)
		}
	}
}

func TestFastUnmarked(t *testing.T) {
	// Deliberately omit the standalone marker wrapper while supplying
	// a real three-seat provider with hidden hands.
	g := testgame.Plugin()
	g.GateLimits = plugin.GateLimits{Decisions: 407, Breadth: 321}
	dir := filepath.Join(t.TempDir(), "unmarked")
	var out bytes.Buffer
	if code := Run([]string{"fast", "--game", g.ID, "--seeds", "1", "--out", dir}, &out, "", g); code != 1 {
		t.Fatalf("unmarked fast result %d %s", code, &out)
	}
	want := "unavailable"
	if len(partitions("TESTGAME")) > 0 {
		want = "not-applicable"
	}
	if !strings.Contains(out.String(), "privacy "+want+"\n") || !strings.Contains(out.String(), `"Status":"`+want+`"`) {
		t.Fatal("missing privacy status", &out)
	}
	b, err := os.ReadFile(filepath.Join(dir, "conformance", "plan.json"))
	var p evidence.Plan
	if err != nil || json.Unmarshal(b, &p) != nil || p.Limits != [2]int{407, 321} {
		t.Fatal("lost profile", err)
	}
	out.Reset()
	if Run([]string{"judge", filepath.Join(dir, "privacy")}, &out, "", g) == 0 {
		t.Fatal("unmarked privacy passed")
	}
}
