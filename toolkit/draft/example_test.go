package draft_test

import (
	"errors"
	"fmt"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/draft"
)

// The Provider owns this private fact. Edits carry no window.
type edited struct {
	Change draft.Change
	Window *exec.Window
}

type txSurface interface {
	Emit(exec.Fact) error
	Join(bool) (exec.Window, error)
}

// Call from Provider.Apply with the authorized owner's sheet. Join is the
// seal boundary. It stops preview before answering, and returns progress
// only on commit. Check never calls it for edits or denials.
func emitEdit(tx txSurface, s draft.Sheet, seat string, a wire.Action, rules draft.Rules) error {
	view, _ := s.Observe(seat)
	var progress *exec.Window
	change, reject, err := s.Check(seat, view.Basis, a, rules, func(stop wire.Stop) error {
		if stop.Reason != "other-seat" {
			return errors.New("unexpected draft boundary")
		}
		w, err := tx.Join(false)
		if err == nil {
			progress = &w
		}
		return err
	})
	if err != nil {
		return err
	}
	if reject != nil {
		slot := ""
		if reject.Slot != nil {
			slot = *reject.Slot
		}
		return exec.Reject(reject.Code, slot, reject.RuleRef)
	}
	body, err := wire.Canonical(edited{Change: change, Window: progress})
	if err != nil {
		return err
	}
	return tx.Emit(exec.Fact{Kind: "edited", Ver: 1, RuleRef: rules.RuleRef, Audience: []string{seat}, Body: body})
}

// Run with go test -run '^ExampleSheet_Check$' ./toolkit/draft.
func ExampleSheet_Check() {
	engine, err := openTable(auction{})
	if err != nil {
		panic(err)
	}
	// The test host publishes successful proposals in memory.
	n := 0
	send := func(r wire.Request) wire.Data {
		r.V, r.Match = 1, "pair"
		if r.IsWrite() {
			n++
			r.CommandID = fmt.Sprintf("example_write_%04d", n)
		}
		out := engine.Prepare(r, nil)
		if !out.Result.OK {
			panic(out.Result.Reject.Code)
		}
		if out.Publish != nil {
			if err := out.Publish(); err != nil {
				panic(err)
			}
		}
		return out.Result.Data
	}
	basis := func(seat string) string {
		p := send(wire.Request{Cmd: "view", Seat: seat}).(wire.ViewData).View.Prompts[0]
		return fmt.Sprintf("%s@%d", p.ID, p.Ver)
	}
	cfg := config()
	send(wire.Request{Cmd: "new", Seat: "A", Game: "DEMO", Config: &cfg})
	send(action("commit", "A", basis("A"), parentAction("collect")))
	for _, seat := range cfg.Seats {
		token := basis(seat)
		node := send(wire.Request{Cmd: "expand", Seat: seat, Basis: token}).(wire.ExpandData).Node
		send(action("draft", seat, token, wire.Action{Kind: "draft.add", Path: node.Options[0].Path}))
		seal := op("seal", "")
		p := send(action("preview", seat, basis(seat), seal)).(wire.PreviewData)
		fmt.Println(seat, p.Stop.Reason)
		send(action("draft", seat, basis(seat), seal))
	}
	data := send(action("commit", "A", basis("A"), parentAction("publish"))).(wire.WriteData)
	fmt.Println(data.Events[0].Event.Kind, data.View.Tracks[0].Value, data.View.Tracks[1].Value)
	// Output:
	// A other-seat
	// B other-seat
	// publish 3 3
}
