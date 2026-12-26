package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/game"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/judge"
	"bge.invalid/engine/gate/testgame"
	"bge.invalid/engine/wire"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "gate" && os.Args[2] == "crash-child" {
		os.Exit(Run(os.Args[2:], os.Stdout, "", demo.Game(), testgame.Plugin()))
	}
	if len(os.Args) > 1 && os.Args[1] == "crash-child" {
		os.Exit(run(os.Args[1:]))
	}
	os.Exit(m.Run())
}
func bundle(t *testing.T, game, kind, variant string, seeds int) (string, judge.Trust) {
	t.Helper()
	a, ok := lookup(game)
	if !ok {
		t.Fatal(game)
	}
	dir := filepath.Join(t.TempDir(), "job")
	h, err := launch(a, kind, variant, seeds, dir)
	if err != nil {
		t.Fatal(err)
	}
	id, err := evidence.Self()
	if err != nil {
		t.Fatal(err)
	}
	pin := trust(id)
	pin.Plan = h
	return dir, pin
}
func check(t *testing.T, game, kind, variant, status, category string) {
	t.Helper()
	dir, pin := bundle(t, game, kind, variant, 1)
	v, err := judge.Verify(dir, pin)
	if err != nil || v.Status != status || v.Category != category || v.Units != 1 {
		t.Fatalf("%s %s %s got %s %s %v", game, kind, variant, v.Status, v.Category, err)
	}
	t.Log(game, kind, variant, v.Status, v.Category)
}
func TestReference(t *testing.T) {
	for _, game := range []string{"DEMO", "TESTGAME"} {
		check(t, game, "conformance", "", "pass", "")
	}
	check(t, "DEMO", "privacy", "", "not-applicable", "no-partitions")
}

func TestPrivacyCaptureVerdict(t *testing.T) {
	for _, id := range []string{"DEMO", "TESTGAME"} {
		want, judgeCode := "not-applicable", 1
		if id == "TESTGAME" {
			want = "unavailable"
			if len(partitions(id)) > 0 {
				want, judgeCode = "pass", 0
			}
		}
		c := standalone()
		dir := filepath.Join(t.TempDir(), "capture")
		var out bytes.Buffer
		if code := c.run([]string{"privacy", "--game", id, "--out", dir}, &out, &out); code != 0 ||
			!strings.Contains(out.String(), "privacy "+want+"\n") || !strings.Contains(out.String(), `"Status":"`+want+`"`) {
			t.Fatalf("capture exit %d %s", code, &out)
		}
		out.Reset()
		if code := c.run([]string{"judge", dir}, &out, &out); code != judgeCode || !strings.Contains(out.String(), `"Status":"`+want+`"`) {
			t.Fatalf("judge exit %d %s", code, &out)
		}
	}
}
func TestTrustAndClosure(t *testing.T) {
	dir, pin := bundle(t, "DEMO", "conformance", "", 2)
	if v, err := judge.Verify(dir, pin); err != nil || v.Units != 2 || v.Status != "pass" {
		t.Fatal(v, err)
	}
	external := judge.Trust{Plan: pin.Plan, Binary: pin.Binary, Tags: pin.Tags}
	if v, err := judge.Verify(dir, external); err != nil || v.Status != "pass" {
		t.Fatal(v, err)
	}
	for _, field := range []string{"tags", "binary", "plan", "pins", "platform", "source"} {
		t.Run(field, func(t *testing.T) {
			bad := pin
			switch field {
			case "tags":
				bad.Tags += "other"
			case "binary":
				bad.Binary = strings.Repeat("1", 64)
			case "plan":
				bad.Plan = strings.Repeat("0", 64)
			case "pins":
				bad.Games = trust(evidence.Identity{}).Games
				delete(bad.Games, "DEMO")
			case "source":
				bad.Plan = ""
				bad.Source = "different"
			case "platform":
				bad.Plan = ""
				bad.Platform = "different"
			}
			if _, err := judge.Verify(dir, bad); err == nil {
				t.Fatal("accepted foreign trust")
			}
		})
	}
	for _, damage := range []string{"flip", "remove", "truncate", "pin", "tail", "duplicate", "reseal", "plan"} {
		t.Run(damage, func(t *testing.T) {
			path := filepath.Join(dir, "units", "00000000.unit")
			if damage == "truncate" {
				path = filepath.Join(dir, "checkpoint")
			}
			if damage == "pin" || damage == "plan" {
				path = filepath.Join(dir, "plan.json")
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			orig := bytes.Clone(b)
			defer func() {
				if err := os.WriteFile(path, orig, 0600); err != nil {
					t.Fatal(err)
				}
			}()
			switch damage {
			case "remove":
				err = os.Remove(path)
			case "truncate":
				b = b[:len(b)-1]
			case "tail":
				b = append(b, '\n')
			case "pin":
				b = bytes.Replace(b, []byte("demo-data-v1"), []byte("demo-data-v2"), 1)
			case "plan":
				b = bytes.Replace(b, []byte("[0,1]"), []byte("[1,0]"), 1)
			case "duplicate":
				extra := filepath.Join(dir, "units", "00000002.unit")
				err = os.WriteFile(extra, b, 0600)
				defer os.Remove(extra)
			default:
				b[len(b)-3] ^= 1
				if damage == "reseal" {
					copy(b, evidence.Hash(b[65:]))
				}
			}
			if damage != "remove" && err == nil {
				err = os.WriteFile(path, b, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			local := pin
			local.Plan = ""
			if _, err := judge.Verify(dir, local); err == nil {
				t.Fatal("accepted damaged evidence")
			}
		})
	}
}

func TestFixedTape(t *testing.T) {
	a, _ := lookup("DEMO")
	a.Script = func(i int) []wire.Request {
		return []wire.Request{
			{V: 1, Cmd: "new", Match: "m", Seat: "A", Game: "DEMO", Config: &a.Setups[i], CommandID: "demo_create_0001"},
			{V: 1, Cmd: "commit", Match: "m", Seat: "A", Basis: "p1@1", CommandID: "demo_finish_0001", Action: &wire.Action{Kind: "finish", Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}}}},
		}
	}
	dir := filepath.Join(t.TempDir(), "e")
	plan, err := launch(a, "conformance", "", 1, dir)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := evidence.Self()
	pin := trust(id)
	pin.Plan = plan
	v, err := judge.Verify(dir, pin)
	if err != nil || v.Category != "fixed-tape-only" {
		t.Fatal(v, err)
	}
}

func TestSemanticRefusals(t *testing.T) {
	for _, tc := range []struct{ role, why string }{
		{"retry", "retry"}, {"preview", "preview-prefix"}, {"leaf", "offered-rejected"}, {"settle", "offered-rejected"}, {"replay", "replay"}, {"restore", "restore"}, {"stale", "stale"}, {"unlisted", "unlisted"},
	} {
		t.Run(tc.role, func(t *testing.T) {
			a, _ := lookup("DEMO")
			id, _ := evidence.Self()
			cfg, _ := wire.Canonical(a.Setups[0])
			p := evidence.Plan{Format: "gate-v1", Producer: id, Gate: "conformance", Pins: testPins(t, a), Configs: []string{string(cfg)}, Tapes: []string{"seeded"}, Seeds: []uint64{0}}
			u := capture(a, p, 0, 0)
			for i, r := range u.Rows {
				if r.Kind != tc.role {
					continue
				}
				switch tc.role {
				case "replay", "restore":
					r.B = "mismatch"
				case "preview", "retry":
					v, _ := wire.DecodeResponse([]byte(r.Reply))
					if tc.role == "retry" {
						v.Replayed = false
					} else {
						d := v.Data.(wire.PreviewData)
						d.Events[0].Kind = "altered"
						v.Data = d
					}
					b, _ := wire.Canonical(v)
					r.Reply = string(b)
				default:
					v := wire.Failure("BAD_CURSOR")
					if tc.role == "unlisted" {
						v = wire.Failure("USAGE")
					}
					b, _ := wire.Canonical(v)
					r.Reply = string(b)
					r.Exit = v.ExitCode()
				}
				u.Rows[i] = r
				break
			}
			expectCategory(t, p, u, tc.why)
		})
	}
}
func expectCategory(t *testing.T, p evidence.Plan, u evidence.Unit, why string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "fresh")
	w, err := evidence.Start(dir, p)
	if err != nil || w.Append(u) != nil || w.Seal() != nil {
		t.Fatal("write")
	}
	pin := trust(p.Producer)
	pin.Plan = w.PlanHash()
	v, err := judge.Verify(dir, pin)
	if err != nil || v.Category != why || v.Status != "fail" {
		t.Fatalf("want %s got %s/%s %v", why, v.Status, v.Category, err)
	}
}

func testPins(t *testing.T, a gate.Adapter) game.Versions {
	t.Helper()
	f, err := a.Factory()
	if err != nil {
		t.Fatal(err)
	}
	return f.Versions
}

func lookup(id string) (gate.Adapter, bool) {
	a, ok := standalone().titles[id]
	return a, ok
}
func trust(id evidence.Identity) judge.Trust { return standalone().trust(id) }
func launch(a gate.Adapter, kind, variant string, count int, dir string) (string, error) {
	return standalone().launch(a, kind, variant, count, dir)
}
func capture(a gate.Adapter, p evidence.Plan, i int, n uint64) evidence.Unit {
	return standalone().capture(a, p, i, n)
}
