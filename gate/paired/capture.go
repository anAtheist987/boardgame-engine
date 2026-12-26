package paired

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"time"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/gate/stream"
	"bge.invalid/engine/gate/trace"
	"bge.invalid/engine/gate/trace/journal"
	"bge.invalid/engine/wire"
)

// The private tagged worker observes every request, including probes and
// retries. Rehearsals retain only the digests and terminal sample.
func capture(a gate.Adapter, index int, s Seed, dst io.Writer) error {
	return walk(a, index, s, dst, nil)
}

func walk(a gate.Adapter, index int, s Seed, dst io.Writer, check *SetupCheck) error {
	if s.Setup < 0 || s.Setup >= len(a.Setups) {
		return refused
	}
	c := a.Setups[s.Setup]
	cfg, err := wire.Canonical(c)
	if err != nil {
		return refused
	}
	seed := trace.Seed{SeedHex: fmt.Sprintf("%x", play.Seed(s.Seed)), Seats: c.Seats, ConfigDigest: "sha256:" + bridge.Sum(cfg)}
	var segment bytes.Buffer
	w, err := trace.Segment(&segment, index, a.Game.ID, seed, rowLimit)
	if err != nil || w.Start(index, seed.SeedHex, cfg) != nil {
		return refused
	}
	var head trace.Trace
	var receipt string
	observe := func(e play.Event) {
		if err != nil {
			return
		}
		kind := trace.Read
		switch {
		case !e.Response.OK:
			kind = trace.Reject
		case e.Response.Replayed:
			kind = trace.Retry
		case e.Request.Cmd == "new":
			kind = trace.Create
		case e.Request.IsWrite():
			kind = trace.Write
		case e.Request.Cmd == "preview":
			kind = trace.Preview
		}
		request, e1 := wire.Canonical(e.Request)
		var raw []byte
		if e.Response.Receipt != nil {
			raw, err = wire.Canonical(*e.Response.Receipt)
		}
		if e1 != nil || err != nil {
			err = refused
			return
		}
		if e.Step != nil {
			head, err = advance(e, c.Seats, head.RNGCounter)
			if err != nil {
				return
			}
			receipt = "sha256:" + bridge.Sum(raw)
		}
		data := append(bytesOf(map[string]any{"v": 1, "ok": true, "data": head}), '\n')
		err = w.Capture(kind, request, raw, data)
		if err == nil && e.Request.Cmd == "view" && e.Response.OK {
			v, ok := e.Response.Data.(wire.ViewData)
			h, x := wire.Digest(v.View)
			if !ok || x != nil || head.ViewHashes[e.Request.Seat] != h {
				err = refused
			}
		}
	}
	var proof audit
	if check == nil {
		if play.Run(a, s.Setup, s.Seed, play.Options{Observe: observe}).Reason != "terminal" {
			return refused
		}
	} else {
		var e error
		proof, e = collect(a, s, *check, observe)
		if e != nil {
			return e
		}
	}
	if err != nil {
		return err
	}
	if w.End("terminal") != nil {
		return refused
	}
	t := stream.Terminal{Index: uint64(index), Seed: seed.SeedHex, Seq: uint64(head.Seq), Steps: uint64(head.Seq - 1), Counter: uint64(head.RNGCounter), State: head.StateHash, Views: head.ViewHashes, Receipt: receipt}
	payload := segment.Bytes()
	if check != nil {
		payload, err = proof.pack(payload)
		if err != nil {
			return err
		}
	}
	frame, err := journal.Pack(t, payload)
	if err != nil {
		return err
	}
	n, err := dst.Write(frame)
	if err != nil || n != len(frame) {
		return refused
	}
	return nil
}

func advance(e play.Event, seats []string, counter int64) (trace.Trace, error) {
	st := e.Step
	t := trace.Trace{Seq: st.Seq, StateHash: st.StateHash, ViewHashes: map[string]string{}, EventDigests: map[string]string{}}
	var views map[string]struct {
		Data struct{ View json.RawMessage }
	}
	var draws []json.RawMessage
	if json.Unmarshal(st.Projections, &views) != nil || len(views) != len(seats) || json.Unmarshal(st.Random, &draws) != nil || draws == nil {
		return t, refused
	}
	t.RNGCounter = counter + int64(len(draws))
	t.RNGTraceDigest = "sha256:" + bridge.Sum(st.Random)
	// Keep prompts in roster order, preserving their exact canonical encoding.
	prompts := []json.RawMessage{}
	for _, seat := range seats {
		raw := views[seat].Data.View
		var v struct{ Prompts []json.RawMessage }
		if json.Unmarshal(raw, &v) != nil || v.Prompts == nil {
			return t, refused
		}
		prompts = append(prompts, v.Prompts...)
		t.ViewHashes[seat] = "sha256:" + bridge.Sum(raw)
		batch, ok := st.Batches[seat]
		if !ok {
			batch = []wire.VisibleEvent{}
		}
		digest, err := wire.Digest(batch)
		if err != nil {
			return t, refused
		}
		t.EventDigests[seat] = digest
	}
	h, err := wire.Digest(prompts)
	t.DecisionsDigest = h
	return t, err
}

func unit(a gate.Adapter, args []string, dst io.Writer) error {
	if len(args) != 5 && len(args) != 6 {
		return refused
	}
	i, e1 := strconv.Atoi(args[0])
	setup, e2 := strconv.Atoi(args[1])
	seed, e3 := strconv.ParseUint(args[2], 10, 64)
	delay, e4 := strconv.Atoi(args[3])
	f, err := a.Factory()
	if err != nil || e1 != nil || e2 != nil || e3 != nil || e4 != nil || delay < 0 || delay > 30000 || hash([]any{f.Versions, a.Setups, a.Limits, a.Game.GateSchedule}) != args[4] {
		return refused
	}
	if len(args) == 6 {
		check, err := setupCheck(a, setup)
		if err != nil || delay != 0 || hash(check) != args[5] {
			return refused
		}
		return walk(a, i, Seed{setup, seed}, dst, &check)
	}
	time.Sleep(time.Duration(delay) * time.Millisecond)
	return capture(a, i, Seed{setup, seed}, dst)
}
