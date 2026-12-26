package kernel_test

import (
	"errors"
	"testing"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

func TestVisibleHistory(t *testing.T) {
	p := kernel.Progress{{Offset: 0, Seq: 1, Events: 1}, {Offset: 2, Seq: 2, Events: 3}, {Offset: 40, Seq: 8, Events: 4}}
	rows := map[int64][]wire.VisibleEvent{0: {{Kind: "created"}}, 2: {{Kind: "before"}, {Kind: "after", Fields: wire.Fields{"value": 1}}}, 40: {{Kind: "broadcast"}}}
	read := func(i int64) ([]wire.VisibleEvent, error) { return rows[i], nil }
	if p.Rev() != 3 {
		t.Fatal("global gap in rev")
	}
	out, code := p.Page(2, 2, read)
	if code != "" || len(out.Events) != 2 || out.After != 4 || out.Events[0].EventID != 3 || out.Events[0].Rev != 2 ||
		out.Events[1].EventID != 4 || out.Events[1].Rev != 3 || out.Events[1].Event.Kind != "broadcast" {
		t.Fatal("incorrect page")
	}
	out.Events[0].Event.Fields["value"] = 2
	if rows[2][1].Fields["value"] != 1 {
		t.Fatal("log alias")
	}
	if tail, code := p.Page(4, 1, read); code != "" || len(tail.Events) != 0 || tail.After != 4 {
		t.Fatal("empty page")
	}
	for _, pair := range [][2]int64{{-1, 1}, {5, 1}, {1, 0}, {1, 201}} {
		if _, code := p.Page(pair[0], pair[1], read); code != "USAGE" {
			t.Fatal("watermark or limit")
		}
	}
	for _, bad := range []func(int64) ([]wire.VisibleEvent, error){
		func(int64) ([]wire.VisibleEvent, error) { return nil, nil },
		func(int64) ([]wire.VisibleEvent, error) { return nil, errors.New("private diagnostics") },
	} {
		if o, code := p.Page(0, 1, bad); code != "STORE_FAULT" || len(o.Events) > 0 {
			t.Fatal("corrupt batch")
		}
	}
	if row, ok := p.Target(2, 2); !ok || row.Seq != 2 {
		t.Fatal("undo rank")
	}
	for _, rank := range []int64{0, 1, 3, 4} {
		if _, ok := p.Target(rank, 2); ok {
			t.Fatal("invalid undo rank")
		}
	}
	a := int64(3)
	if ready, c := p.Ready(&a, true, false); ready || c != "" {
		t.Fatal("same rev woke wait")
	}
	if ready, c := p.Ready(&a, false, true); !ready || c != "" {
		t.Fatal("terminal wait")
	}
	a++
	if _, c := p.Ready(&a, false, true); c != "USAGE" {
		t.Fatal("future rev")
	}
	if ready, c := p.Ready(nil, true, false); !ready || c != "" {
		t.Fatal("initial wait")
	}
}
