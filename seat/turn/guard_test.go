package turn

import (
	"context"
	"slices"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/wire"
)

func TestRejectMixedAndReserved(t *testing.T) {
	f := setup(t, demo.Factory(), "A")["A"]
	for _, mode := range []string{"mixed", "foreign", "reserved", "size", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			c := f.config
			if mode == "size" {
				c.OptionBytes = 3
			}
			s := start(t, c, func(ctx context.Context, q wire.Request) wire.Response {
				if q.IsWrite() {
					t.Error("unexpected write")
				}
				r := f.delegate(ctx, q)
				switch mode {
				case "mixed":
					if q.Cmd == "expand" {
						r.Rev++
					}
				case "foreign":
					if q.Cmd == "view" {
						r.Data.(wire.ViewData).View.Prompts[0].Seat = "B"
					}
				case "reserved":
					if q.Cmd == "table" {
						d := r.Data.(wire.StatusData)
						d.Policy.Level = "L2"
						r.Data = d
					}
				}
				return r
			})
			switch mode {
			case "mixed":
				command(t, s, "next", "STALE_BASIS")
			case "foreign":
				command(t, s, "next", "NOT_YOURS")
			case "size":
				command(t, s, "next", "OPTION_TOO_LARGE")
			default:
				command(t, s, "next", "prompt")
				command(t, s, "show 1", "preview")
				if mode == "reserved" {
					command(t, s, "do 1", "CONFIRM_REQUIRED")
				} else {
					command(t, s, "show 1 extra", "USAGE")
					command(t, s, "do 1", "SHOW_REQUIRED")
				}
			}
		})
	}
}

func TestSteps(t *testing.T) {
	lo, hi, delta := int64(-2), int64(5), int64(3)
	n := wire.ActionNode{Slot: wire.Slot{Name: "amount", Kind: "int", Min: &lo, Max: &hi, Step: &delta}}
	var got []int64
	for v := range steps(n) {
		got = append(got, *v.Number)
	}
	if !slices.Equal(got, []int64{-2, 1, 4}) {
		t.Fatal("step bounds")
	}
	lo, hi = 0, 2
	n.Slot.Kind = "subset"
	n.Options = []wire.Option{{ID: "z"}, {ID: "a"}, {ID: "m"}}
	values := slices.Collect(steps(n))
	if len(values) != 7 || values[0].IDs == nil || len(values[0].IDs) != 0 || !slices.Equal(values[4].IDs, []string{"z", "a"}) {
		t.Fatal("subset order")
	}
}
