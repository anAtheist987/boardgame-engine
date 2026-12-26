package exec

import (
	"bytes"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"strconv"

	"bge.invalid/engine/kernel"
)

// A private SHA-256 state after the last Back element, before the closing
// bracket. Never share a mutable hash between speculative proposals.
type undoPrefix struct {
	seq   int64
	count int
	state []byte
}

func undoStart(h frontier) string {
	return `{"Head":{"Amended":` + strconv.FormatBool(h.Amended) + `,"Back":[`
}

// Restore has already checked the full digest and canonical spelling of
// every snapshot. Rebuild once so the first commit can extend that proof.
func restoredPrefix(h frontier) undoPrefix {
	if len(h.Back) == 0 {
		return undoPrefix{}
	}
	sum := sha256.New()
	sum.Write([]byte(undoStart(h)))
	for i, b := range h.Back {
		if i != 0 {
			sum.Write([]byte{','})
		}
		sum.Write(b)
	}
	state, err := sum.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		return undoPrefix{}
	}
	return undoPrefix{h.Seq, len(h.Back), state}
}

// Called with extended=true only at the single immutable append site.
// Encode the last element in its original nesting context. This checks
// depth, canonical bytes and member order without walking prior snapshots.
func (e *engine[S]) proposalHash(h frontier, extended bool) (string, undoPrefix) {
	n := len(h.Back)
	if !extended || n == 0 || n != len(e.head.Back)+1 || h.Amended != e.head.Amended || h.Floor != e.head.Floor ||
		h.Seq != e.head.Seq+1 {
		return e.hash(h), undoPrefix{}
	}
	prefix := e.undo
	sum := sha256.New()
	start := []byte(undoStart(h))
	if n == 1 {
		sum.Write(start)
	} else {
		if prefix.seq != e.head.Seq || prefix.count != n-1 || sum.(encoding.BinaryUnmarshaler).UnmarshalBinary(prefix.state) != nil {
			return e.hash(h), restoredPrefix(h)
		}
		sum.Write([]byte{','})
	}
	last := h.Back[n-1]
	single := h
	single.Back = h.Back[n-1:]
	packet := canonical(struct {
		Versions kernel.Versions
		Head     frontier
	}{e.pins, single})
	end := len(start) + len(last)
	if len(packet) <= end || !bytes.HasPrefix(packet, start) || !bytes.Equal(packet[len(start):end], last) || packet[end] != ']' {
		return e.hash(h), undoPrefix{}
	}
	sum.Write(last)
	state, err := sum.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		return e.hash(h), undoPrefix{}
	}
	sum.Write(packet[end:])
	digest := "sha256:" + hex.EncodeToString(sum.Sum(nil))
	if checkUndoHash {
		require(digest == e.hash(h), "incremental undo hash differs from full frontier digest")
	}
	return digest, undoPrefix{h.Seq, n, state}
}
