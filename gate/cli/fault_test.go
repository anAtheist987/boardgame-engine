package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/gametest"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/testgame"
	"bge.invalid/engine/wire"
)

const privateMarker = "panic_detail_private_only"

type faultGame struct {
	*testgame.Game
	settle bool
}

func (g faultGame) Apply(tx *game.Tx[testgame.State], seat, key string, a wire.Action) error {
	if g.settle {
		if err := tx.Boundary(wire.Stop{Reason: "hidden", RuleRef: wire.Refs{"TESTGAME:rules#1"}}); err != nil {
			return err
		}
	}
	panic(privateMarker)
}

func faultFactory(settle bool) game.Factory {
	return game.Bind[testgame.State](faultGame{new(testgame.Game), settle}, testgame.Versions(), "uncertified")
}

func TestPrivateMatchFault(t *testing.T) {
	m := gametest.New(t, faultFactory(false), testgame.Config())
	if _, ok := m.LastFault(); ok {
		t.Fatal("fault on clean match")
	}
	before := m.Journal()
	action := wire.Action{Kind: "plot", Path: wire.Path{{Name: "kind", IDs: []string{"plot"}}}}
	r := m.Commit("A", "p1@1", action)
	if !bytes.Equal(gametest.Canonical(t, r), gametest.Canonical(t, wire.Failure("PROVIDER_FAULT"))) {
		t.Fatal("unexpected public response", r.Reject)
	}
	if f, ok := m.LastFault(); !ok || f.Method != "Apply" || f.Detail != privateMarker || f.Seat != "A" || f.Key != "plot" {
		t.Fatal("missing private diagnostic", f)
	}
	if j := m.Journal(); j.Records() != before.Records() || !before.Equal(0, j, 0) {
		t.Fatal("fault reached the journal")
	}
	if _, ok := m.RestartFromCheckpoint().LastFault(); ok {
		t.Fatal("fault persisted across restart")
	}
}

func TestPrivateGateFault(t *testing.T) {
	for _, settle := range []bool{false, true} {
		title := testgame.Plugin()
		title.Load = func(string) (game.Factory, error) { return faultFactory(settle), nil }
		dir := filepath.Join(t.TempDir(), "gate")
		var out bytes.Buffer
		if Run([]string{"conformance", "--game", title.ID, "--out", dir}, &out, "", title) != 0 {
			t.Fatal("capture failed", out.String())
		}
		if Run([]string{"judge", dir}, &out, "", title) != 1 || bytes.Contains(out.Bytes(), []byte(privateMarker)) {
			t.Fatal("fault not judged privately", out.String())
		}
		raw, err := os.ReadFile(filepath.Join(dir, "units", "00000000.unit"))
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n"))[2:] {
			var row evidence.Row
			if json.Unmarshal(line, &row) != nil || bytes.Contains([]byte(row.Reply+row.Request), []byte(privateMarker)) {
				t.Fatal("invalid or contaminated wire capture")
			}
			if row.Exit == wire.ExitInternal && (row.Kind == "settle") == settle {
				var f gametest.Fault
				if json.Unmarshal([]byte(row.Label), &f) != nil || f.Detail != privateMarker || f.Method != "Apply" || f.Seat != "A" || f.Key != "plot" {
					t.Fatal("missing private evidence", row.Kind)
				}
				found = true
			}
		}
		if !found {
			t.Fatal("no faulted evidence row", settle)
		}
	}
}
