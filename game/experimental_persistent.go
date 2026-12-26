package game

import "bge.invalid/engine/toolkit/im"

// Persistent is experimental. Select it explicitly for fully exported
// authoritative fields. Byte re-encoding cannot detect a field lost on
// the first pack. Check private views and continuation after restore.
//
// Persistent selects Plain for an exported, versioned state on persistent
// collections. A failed proof produces an incomplete codec, just like a
// missing check. Use explicit tags for nullable Opt payloads. As for Plain,
// do not rely on hidden fields, anonymous field promotion or custom codecs.
// The im JSON readers rebuild fresh containers. Plain checks the invariants
// and requires the original bytes on re-encoding, including key order.
func Persistent[S any](check func(S) error) Codec[S] {
	if im.ProofOf[S]() != nil {
		return Codec[S]{}
	}
	return Plain(check)
}
