package draft

import (
	"bytes"
	"encoding/json"
	"errors"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/im"
	"bge.invalid/engine/toolkit/secret"
)

type snapshot struct {
	Version   int             `json:"v"`
	Owner     wire.ID         `json:"owner"`
	Basis     string          `json:"basis"`
	Items     []Item          `json:"items"`
	Used      []wire.ID       `json:"used"`
	Sealed    bool            `json:"sealed"`
	Published bool            `json:"published"`
	Parts     json.RawMessage `json:"parts"`
}

// Encode captures a private Provider snapshot including retired IDs and
// partition audiences. Never use these bytes as a projection or event.
func (s Sheet) Encode() ([]byte, error) {
	if s.owner == "" {
		return nil, errors.New("unbound draft")
	}
	parts, err := s.parts.Encode()
	if err != nil {
		return nil, err
	}
	return wire.Canonical(snapshot{1, s.owner, s.basis(), s.rows(), s.used.Slice(), s.sealed, s.published, parts})
}

// Decode restores a canonical snapshot without Apply or any live boundary.
// Game-specific legality and the outer checkpoint digest belong to the caller.
func Decode(data []byte) (Sheet, error) {
	var state snapshot
	bad := errors.New("invalid private draft checkpoint")
	if json.Unmarshal(data, &state) != nil || state.Version != 1 {
		return Sheet{}, bad
	}
	s, err := New(state.Owner, state.Basis)
	if err != nil {
		return Sheet{}, bad
	}
	// Used is in insertion order. Surviving rows must be a subsequence.
	position := make(map[string]int, len(state.Used))
	for i, id := range state.Used {
		if !wire.ValidID(id) || position[id] != 0 {
			return Sheet{}, bad
		}
		position[id] = i + 1
	}
	last := 0
	for _, item := range state.Items {
		if !validItem(item) || position[item.ID] <= last {
			return Sheet{}, bad
		}
		last = position[item.ID]
	}
	if int64(2*len(state.Used)-len(state.Items)) >= s.version {
		return Sheet{}, bad
	}
	rows := make([]row, len(state.Items))
	for i, item := range state.Items {
		rows[i] = storeRow(item)
	}
	s.items, s.used = im.VecFrom(rows), im.VecFrom(state.Used)
	if state.Sealed {
		s, err = s.freeze()
		if err != nil {
			return Sheet{}, bad
		}
	}
	if state.Published {
		if !s.sealed || s.items.Len() == 0 {
			return Sheet{}, bad
		}
		parts, err := secret.Decode(state.Parts)
		if err != nil {
			return Sheet{}, bad
		}
		want, got := s.parts.Observe(s.owner), parts.Observe(s.owner)
		if len(want) != len(got) {
			return Sheet{}, bad
		}
		for i, p := range got {
			if p.Key != want[i].Key || len(p.Fields) != 0 {
				return Sheet{}, bad
			}
		}
		s.parts, s.published = parts, true
	}
	encoded, err := s.Encode()
	if err != nil || !bytes.Equal(encoded, data) {
		return Sheet{}, bad
	}
	return s, nil
}
