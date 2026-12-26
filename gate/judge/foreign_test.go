package judge

import (
	"bge.invalid/engine/wire"
	"testing"
)

func TestForeignPrompt(t *testing.T) {
	seats := []string{"A", "B"}
	joins := map[[2]string]string{{"A", "p1@1"}: "ordered", {"A", "ctl.undo@7"}: "control"}
	for _, tc := range []struct {
		seat, basis, cmd string
		want             bool
	}{
		{"B", "p1@1", "preview", true}, {"B", "p1@1", "expand", true},
		{"A", "p1@1", "preview", false}, {"C", "p1@1", "preview", false},
		{"B", "ctl.undo@7", "expand", false}, {"B", "ctl.undo@1", "preview", false},
		{"B", "p1@2", "preview", false}, {"B", "p1@1", "commit", false},
	} {
		if foreignPrompt(wire.Request{Cmd: tc.cmd, Seat: tc.seat, Basis: tc.basis}, seats, joins) != tc.want {
			t.Error(tc)
		}
	}
}
