package play_test

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/wire"
)

var sweep = flag.Int("sweep", 30, "seed count (5000 for acceptance)")
var records = flag.String("records", "", "private directory for seed records")

func TestSweep(t *testing.T) {
	count := *sweep
	if testing.Short() {
		count = 5000
	}
	start := time.Now()
	totals := map[string]int{}
	reasons := map[string]int{}
	for i := 0; i < count; i++ {
		if testing.Short() && i > 0 && time.Since(start) > 30*time.Second {
			count = i
			break
		}
		r := play.Run(adapter(), 0, uint64(i), play.Options{})
		reasons[r.Reason]++
		for k, v := range r.Coverage {
			totals[k] += v
		}
		if *records != "" {
			b, err := json.Marshal(r)
			if err != nil || os.WriteFile(filepath.Join(*records, fmt.Sprintf("%08d.json", i)), b, 0600) != nil {
				t.Fatal("record")
			}
		}
	}
	t.Log(count, reasons, totals)
	if count == 0 || reasons["terminal"]*100 < count*99 {
		t.Fail()
	}
	if count >= 30 {
		for _, key := range []string{"join.any", "join.ordered", "join.all", "control.undo", "slot.subset", "slot.int", "slot.space", "slot.entity", "slot.enum", "node.paged", "stop.hidden", "stop.other-seat", "stop.random", "stop.none", "kind.pass", "kind.block", "kind.draft.add", "kind.draft.remove", "kind.draft.seal", "kind.plot", "kind.launch", "kind.resolve"} {
			if totals[key] == 0 {
				t.Error("missing", key)
			}
		}
	}
}
func capture(dst *[]string) play.Options {
	return play.Options{Observe: func(e play.Event) {
		a, _ := wire.Canonical(e.Request)
		b, _ := wire.Canonical(e.Response)
		*dst = append(*dst, string(a), string(b))
	}}
}
func TestRepeat(t *testing.T) {
	var x, y, z []string
	play.Run(adapter(), 0, 0, capture(&x))
	play.Run(adapter(), 0, 0, capture(&y))
	play.Run(adapter(), 0, 1, capture(&z))
	if !reflect.DeepEqual(x, y) || reflect.DeepEqual(x, z) {
		t.Fatal("seed reproducibility")
	}
	for _, key := range []string{"breadth-limit", "decision-limit"} {
		a := adapter()
		if key == "breadth-limit" {
			a.Limits.Breadth = 5
		} else {
			a.Limits.Decisions = 1
		}
		if play.Run(a, 0, 1, play.Options{}).Reason != key {
			t.Error(key)
		}
	}
}
