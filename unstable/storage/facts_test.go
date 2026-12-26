package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func TestFactEnvelope(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, hooks())
	a, b, _, _ := fixture(t)
	appendTest(t, s, a)
	good := b.Step.Facts
	for name, bad := range map[string]string{
		"missing":            "",
		"null":               "null",
		"object":             "{}",
		"null element":       "[null]",
		"empty element":      "[{}]",
		"no audience":        `[{"body":{},"kind":"draw","ruleRef":["DEMO:rules#1"],"ver":1}]`,
		"unknown key":        `[{"audience":[],"body":{},"kind":"draw","ruleRef":["DEMO:rules#1"],"ver":1,"extra":0}]`,
		"wrong case":         `[{"Audience":[],"body":{},"kind":"draw","ruleRef":["DEMO:rules#1"],"ver":1}]`,
		"duplicate key":      `[{"audience":[],"body":{},"kind":"draw","kind":"move","ruleRef":["DEMO:rules#1"],"ver":1}]`,
		"null audience":      `[{"audience":null,"body":{},"kind":"draw","ruleRef":["DEMO:rules#1"],"ver":1}]`,
		"bad seat":           `[{"audience":["a b"],"body":{},"kind":"draw","ruleRef":["DEMO:rules#1"],"ver":1}]`,
		"duplicate audience": `[{"audience":["A","A"],"body":{},"kind":"draw","ruleRef":["DEMO:rules#1"],"ver":1}]`,
		"unordered set":      `[{"audience":["B","A"],"body":{},"kind":"draw","ruleRef":["DEMO:rules#1"],"ver":1}]`,
		"no sources":         `[{"audience":[],"body":{},"kind":"draw","ruleRef":[],"ver":1}]`,
		"bad source":         `[{"audience":[],"body":{},"kind":"draw","ruleRef":["missing"],"ver":1}]`,
		"duplicate source":   `[{"audience":[],"body":{},"kind":"draw","ruleRef":["DEMO:rules#1","DEMO:rules#1"],"ver":1}]`,
		"invalid kind":       `[{"audience":[],"body":{},"kind":"!","ruleRef":["DEMO:rules#1"],"ver":1}]`,
		"invalid version":    `[{"audience":[],"body":{},"kind":"draw","ruleRef":["DEMO:rules#1"],"ver":0}]`,
		"null body":          `[{"audience":[],"body":null,"kind":"draw","ruleRef":["DEMO:rules#1"],"ver":1}]`,
		"array body":         `[{"audience":[],"body":[],"kind":"draw","ruleRef":["DEMO:rules#1"],"ver":1}]`,
	} {
		t.Run(name, func(t *testing.T) {
			b.Step.Facts = []byte(bad)
			if err := s.Append(b); err != ErrInvalid {
				t.Fatalf("expected invalid fact, got %v", err)
			}
		})
	}
	if _, found, err := s.Lookup(b.Request); found || err != nil {
		t.Fatal("invalid facts reserved ID", err)
	}
	b.Step.Facts = []byte("[]")
	appendTest(t, s, b)
	closeTest(t, s)
	s = openTest(t, dir, hooks())
	rows, err := s.Rows("A")
	if err != nil || len(rows) != 2 {
		t.Fatal("rows", err)
	}
	for i, want := range [][]byte{good, []byte("[]")} {
		r, err := s.Read(rows[i].Offset)
		if err != nil || !bytes.Equal(r.Step.Facts, want) {
			t.Error("fact bytes changed", err)
		}
	}
}

func TestMalformedFactsWithValidChecksum(t *testing.T) {
	dir := t.TempDir()
	a, _, _, _ := fixture(t)
	a.Step.Facts = []byte(`[{"audience":[],"body":{},"kind":"x","ruleRef":[],"ver":1}]`)
	packet, err := encode(a, "")
	if err != nil {
		t.Fatal(err)
	}
	writeTest(t, dir, "rules.jsonl", append(packet, '\n'))
	if s, err := Open(dir, "m1", hooks()); s != nil || err != ErrStore {
		t.Fatal("recovered invalid envelope", err)
	}
}

// The driver acts as H. Its K double reduces opaque facts in emission order
// and compares the resulting digest with each recorded state hash.
func TestCheckpointEvery32Successes(t *testing.T) {
	dir := t.TempDir()
	a, b, c, _ := fixture(t)
	s := openTest(t, dir, hooks())
	state := int64(0)
	write := func(r Record, seq int64) {
		t.Helper()
		id := fmt.Sprintf("command_%016d", seq)
		r.Request.CommandID = id
		r.Step.Seq = seq
		r.Result.Rev = seq
		r.Result.Receipt = &wire.CommitReceipt{CommandID: id, Rev: seq, Events: [2]int64{seq, seq}, ViewHash: r.Result.Receipt.ViewHash}
		if seq > 1 {
			e := r.Step.Batches["A"][0]
			r.Step.Batches["A"] = []wire.VisibleEvent{e}
			r.Result.Data = wire.WriteData{Events: []wire.StreamEvent{{EventID: seq, Rev: seq, Event: e}}}
		}
		r.Step.Facts = []byte(fmt.Sprintf(`[{"audience":[],"body":{"from":%d},"kind":"advance","ruleRef":["DEMO:rules#1"],"ver":1},{"audience":["A","B"],"body":{"to":%d},"kind":"report","ruleRef":["DEMO:rules#1"],"ver":1}]`, state, state+1))
		state++
		r.Step.StateHash, _ = wire.Digest(state)
		appendTest(t, s, r)
		if seq%32 == 0 {
			payload, _ := wire.Canonical(state)
			if err := s.Checkpoint(payload); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(a, 1)
	for seq := int64(2); seq <= 66; seq++ {
		if seq == 31 || seq == 63 {
			c.Request.CommandID = fmt.Sprintf("rejection_%016d", seq)
			appendTest(t, s, c)
		}
		write(b, seq)
	}
	closeTest(t, s)
	for _, cached := range []bool{true, false} {
		h := hooks()
		var recovered, restored int64
		var replayed []int64
		if cached {
			h.Restore = func(create, at Record, payload []byte) error {
				if create.Genesis == nil || at.Step.Seq != 64 || string(payload) != "64" {
					return errors.New("bad frontier")
				}
				recovered = at.Step.Seq
				restored = recovered
				return nil
			}
		}
		h.Replay = func(r Record) error {
			if r.Step == nil {
				return errors.New("reject entered replay")
			}
			var facts []fact
			if json.Unmarshal(r.Step.Facts, &facts) != nil || len(facts) != 2 || facts[0].Kind != "advance" || facts[1].Kind != "report" ||
				string(facts[0].Body) != fmt.Sprintf(`{"from":%d}`, recovered) || string(facts[1].Body) != fmt.Sprintf(`{"to":%d}`, recovered+1) {
				return errors.New("fact divergence")
			}
			recovered++
			hash, _ := wire.Digest(recovered)
			if r.Step.StateHash != hash || r.Step.Seq != recovered {
				return errors.New("state divergence")
			}
			replayed = append(replayed, recovered)
			return nil
		}
		s = openTest(t, dir, h)
		if recovered != state {
			t.Fatal("wrong final state")
		}
		if cached && (restored != 64 || !reflect.DeepEqual(replayed, []int64{65, 66})) {
			t.Fatal("wrong suffix", restored, replayed)
		}
		if !cached && len(replayed) != 66 {
			t.Fatal("full replay omitted steps")
		}
		rows, err := s.Rows("A")
		if err != nil || len(rows) != 66 || rows[65].Events != 66 {
			t.Fatal("incomplete index", err)
		}
		checkRetry(t, s, c)
		closeTest(t, s)
	}
}
