package wire_test

import (
	"crypto/sha256"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

// BenchmarkReceipt isolates the cost of verifying the public part of a
// storage_load-style counter record. HashOnly starts with canonical bytes
// already in hand and excludes parsing, framing and span verification.
func BenchmarkReceipt(b *testing.B) {
	const rev = 4992
	refs := wire.Refs{"DEMO:rules#1"}
	view := wire.View{
		Tracks: []wire.Track{{ID: "counter", Value: rev, Max: 5001}},
		Prompts: []wire.Prompt{{
			ID: "p1", Seat: "A", Ver: rev, Join: "ordered", Tags: []string{"forced"}, RuleRef: refs,
		}},
	}
	hash, err := wire.Digest(view)
	if err != nil {
		b.Fatal(err)
	}
	event := wire.VisibleEvent{Kind: "advance", Source: "engine", RuleRef: refs, Fields: wire.Fields{"to": rev}}
	packet, err := wire.Canonical(wire.Response{
		V: 1, OK: true, Rev: rev, Now: wire.Now{Yours: []string{"p1"}, Where: []string{"play"}},
		Receipt: &wire.CommitReceipt{
			CommandID: "advance_0000000000004992", Rev: rev, Events: [2]int64{rev, rev}, ViewHash: hash,
		},
		Data: wire.WriteData{View: view, Events: []wire.StreamEvent{{EventID: rev, Rev: rev, Event: event}}},
	})
	if err != nil {
		b.Fatal(err)
	}
	canonical, err := wire.Canonical(view)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("Decode", func(b *testing.B) {
		for b.Loop() {
			if _, err := wire.DecodeResponse(packet); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("ViewDigest", func(b *testing.B) {
		for b.Loop() {
			if got, err := wire.Digest(view); err != nil || got != hash {
				b.Fatal("digest mismatch")
			}
		}
	})
	b.Run("ViewCanonical", func(b *testing.B) {
		for b.Loop() {
			if _, err := wire.Canonical(view); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("HashOnly", func(b *testing.B) {
		for b.Loop() {
			sha256.Sum256(canonical)
		}
	})
}
