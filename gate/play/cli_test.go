//go:build bge_test

package play_test

import (
	"flag"
	"fmt"
	"slices"
	"testing"

	"bge.invalid/engine/gate/play"
)

var cli = flag.String("cli", "", "ordinary client binary")

func TestCLI(t *testing.T) {
	if *cli == "" {
		t.Skip("supply -cli and -sweep")
	}

	for i := range *sweep {
		t.Run(fmt.Sprintf("seed%02d", i), func(t *testing.T) {
			t.Parallel()
			var want, got []string
			a := play.Run(adapter(), 0, uint64(i), capture(&want))
			b, err := play.CLI(adapter(), 0, uint64(i), capture(&got), *cli)
			if err != nil || a.Reason != "terminal" || b.Reason != "terminal" || !slices.Equal(want, got) {
				j := 0
				for j < len(want) && j < len(got) && want[j] == got[j] {
					j++
				}
				t.Fatalf("seed %d exchange %d (%s/%s) %v", i, j/2, a.Reason, b.Reason, err)
			}
			t.Log("exchanges", len(got)/2)
		})
	}
}
