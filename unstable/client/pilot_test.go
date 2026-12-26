package client

import (
	"bytes"
	"strings"
	"testing"

	"bge.invalid/engine/seat/pilot"
)

func TestPilotProcess(t *testing.T) {
	for _, tc := range []struct {
		flags string
		count int
		wait  int64
	}{
		{"", 1, 0},
		{"--wait-ms 0", 1, 0},
		{"--count=3 --wait-ms 60000", 3, 60000},
	} {
		inv, code := Parse(strings.Fields("pilot -m=m.1 -s A "+tc.flags), nil)
		p := inv.Pilot
		if code != "" || p == nil || p.Match != "m.1" || p.Seat != "A" || p.Count != tc.count || p.WaitMS != tc.wait ||
			p.Telemetry != nil || p.Wake != nil || inv.Human || inv.Request.Cmd != "" || inv.Store != "" {
			t.Errorf("bad process config for %q", tc.flags)
		}
	}
	for _, args := range []string{
		"", "-m m", "-s A", "-m m -s .A", "-m m/1 -s A", "-m m -s A -m m",
		"-m m -s A --json-stdin", "-m m -s A --human=true", "-m m -s A --help", "-m m -s A extra",
		"-m m -s A --endpoint x", "-m m -s A --store x", "-m m -s A --count 2 --count=3",
		"-m m -s A --command-id demo_write_00001", "-m m -s A --wait-ms=60001",
		"-m m -s A --count 0", "-m m -s A --count 9007199254740992",
		"-m m -s A --wait-ms 5 --wait-ms 5", "-m m -s A --timeout 1",
	} {
		if inv, code := Parse(strings.Fields("pilot "+args), nil); code != "USAGE" || inv.Pilot != nil || inv.Human {
			t.Errorf("accepted %q or wrong failure", args)
		}
	}
	for _, flag := range []string{"--count", "--wait-ms"} {
		for _, n := range []string{"", "-0", "-1", "+1", "01", "0x1", "1e1", "1.5", "999999999999999999999"} {
			if _, code := Parse([]string{"pilot", "-m", "m", "-s", "A", flag + "=" + n}, nil); code != "USAGE" {
				t.Errorf("accepted %s=%s", flag, n)
			}
		}
	}
}

func TestPilotOutput(t *testing.T) {
	for _, tc := range []struct {
		wake pilot.Wake
		exit int
		line string
	}{
		{pilot.Wake{Reason: "mechanical", Basis: "p@2", Suggestions: []string{"option"}}, 0,
			`{"basis":"p@2","count":1,"reason":"mechanical","suggestions":["option"]}`},
		{pilot.Wake{Reason: "boundary", Code: "CONFIRM_REQUIRED", Stop: "hidden"}, 2,
			`{"code":"CONFIRM_REQUIRED","count":1,"reason":"boundary","stop":"hidden"}`},
		{pilot.Wake{Reason: "rejected", Code: "STALE_BASIS", Fixes: []string{"private"}}, 3,
			`{"code":"STALE_BASIS","count":1,"reason":"rejected"}`},
		{pilot.Wake{Reason: "uncertain", Code: "NOT_YOURS", Basis: "private@1"}, 1,
			`{"code":"OUTCOME_UNKNOWN","count":1,"reason":"uncertain"}`},
	} {
		var out bytes.Buffer
		exit := WritePilot(&out, pilot.Result{Count: 1, Wake: tc.wake})
		if exit != tc.exit || out.String() != tc.line+"\n" {
			t.Errorf("unsafe or incorrect handoff for %s, exit %d", tc.wake.Reason, exit)
		}
	}
}
