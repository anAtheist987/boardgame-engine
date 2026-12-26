package gametest

import (
	"testing"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/wire"
)

// Move is one scripted request. First names successive slots whose first
// advertised option supplies the action. An empty basis then requires exactly
// one prompt. Reject specifies an expected denial instead of success.
type Move struct {
	Request wire.Request
	First   []string
	Reject  string
}

// Play fills omitted version, match and write IDs. Explicit packets can be
// mixed with selections such as Move{Request:q, First:[]string{"kind"}}.
func Play(t testing.TB, m *Match, script ...Move) []wire.Response {
	t.Helper()
	var replies []wire.Response
	for i, move := range script {
		q := move.Request
		if q.V == 0 {
			q.V = 1
		}
		if q.Match == "" {
			q.Match = m.settings.id
		}
		if q.IsWrite() && q.CommandID == "" {
			q.CommandID = m.fresh(q.Seat)
		}
		if len(move.First) > 0 {
			if q.Basis == "" {
				ps := m.Prompts(q.Seat)
				if len(ps) != 1 {
					t.Fatalf("move %d needs an explicit basis", i)
				}
				q.Basis = kernel.Basis(ps[0])
			}
			var path wire.Path
			if q.Action != nil {
				path = q.Action.Path
			}
			for _, slot := range move.First {
				node := m.Expand(q.Seat, q.Basis, path)
				if node.Slot.Name != slot || len(node.Options) == 0 {
					t.Fatalf("move %d: no first option for %s", i, slot)
				}
				path = node.Options[0].Path
			}
			if len(path) == 0 || len(path[0].IDs) != 1 {
				t.Fatalf("move %d has no action kind", i)
			}
			q.Action = &wire.Action{Kind: path[0].IDs[0], Path: path}
		}
		r := m.Do(q)
		if move.Reject == "" {
			m.Must(r)
		} else if r.OK || r.Reject == nil || r.Reject.Code != move.Reject {
			t.Fatalf("move %d: expected %s, got %v", i, move.Reject, r.Reject)
		}
		replies = append(replies, r)
	}
	return replies
}
