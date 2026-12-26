//go:build bge_test

package game_test

import (
	"testing"

	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

func TestCheckedTurn(t *testing.T) {
	for _, status := range []bool{true, false} {
		for _, change := range []string{"stable", "actor", "nil", "context", "alias", "error"} {
			x := spec()
			shared, _ := x.Turn(state{1, []int{1}})
			calls := 0
			x.Turn = func(s state) (*game.Turn, error) {
				calls++
				if calls == 2 {
					switch change {
					case "actor":
						shared.Actor = "B"
					case "nil":
						return nil, nil
					case "context":
						shared.Decision.Context = "two"
					case "alias":
						shared.Where[0] = "changed"
					case "error":
						return nil, game.Reject("ILLEGAL_ACTION", "kind", wire.Refs{"TEST:rules#1"})
					}
				}
				return shared, nil
			}
			p := mustDefine(t, x)
			var err error
			if status {
				_, err = p.Status(state{}, "B")
			} else {
				_, err = p.Decisions(state{}, "B")
			}
			if calls != 2 || (err == nil) != (change == "stable") {
				t.Fatalf("status=%v mutation=%s calls=%d err=%v", status, change, calls, err)
			}
		}
	}
}
