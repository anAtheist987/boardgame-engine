// Frozen dbf2424d toolkit/secret/codec.go for differential tests.
// Only package linkage and colliding names changed.
package draft_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"bge.invalid/engine/kernel/wire"
)

type storeSnapshot struct {
	Version int          `json:"v"`
	Records []storeEntry `json:"records"`
}
type storeEntry struct {
	Owner    wire.ID   `json:"owner"`
	ID       wire.ID   `json:"id"`
	Fields   fields    `json:"fields"`
	Audience []wire.ID `json:"audience"`
}

// decodeStore into the three wire scalar types directly. Decoding through any
// would change integer types and silently round large inputs.
type fields wire.Fields

func (f *fields) UnmarshalJSON(raw []byte) error {
	var members map[string]json.RawMessage
	bad := errors.New("invalid private fields")
	if json.Unmarshal(raw, &members) != nil || members == nil {
		return bad
	}
	out := make(fields, len(members))
	for _, k := range slices.Sorted(maps.Keys(members)) {
		value := members[k]
		switch value[0] {
		case '"':
			var s string
			if json.Unmarshal(value, &s) != nil {
				return bad
			}
			out[k] = s
		case 't', 'f':
			var b bool
			if json.Unmarshal(value, &b) != nil {
				return bad
			}
			out[k] = b
		case 'n':
			return bad
		default:
			var n int64
			if json.Unmarshal(value, &n) != nil {
				return bad
			}
			out[k] = n
		}
	}
	if !wire.ValidFields(out) {
		return bad
	}
	*f = out
	return nil
}

// Encode is for the private Provider checkpoint and state hash only. It
// includes all values and audiences. Never project or log these bytes.
// Embed as json.RawMessage when building a larger canonical storeSnapshot.
func (s Store) Encode() ([]byte, error) {
	state := storeSnapshot{Version: 1, Records: make([]storeEntry, len(s.records))}
	for i, r := range s.records {
		state.Records[i] = storeEntry{r.part.Key.Owner, r.part.Key.ID, r.part.Fields, r.audience}
	}
	return wire.Canonical(state)
}

// decodeStore accepts exactly a versioned canonical private checkpoint. It does
// not issue disclosures. A Provider must separately verify its game catalog.
func decodeStore(data []byte) (Store, error) {
	bad := errors.New("invalid private store checkpoint")
	var state storeSnapshot
	if json.Unmarshal(data, &state) != nil || state.Version != 1 {
		return Store{}, bad
	}
	var s Store
	for _, e := range state.Records {
		if !wire.ValidID(e.Owner) || !wire.ValidID(e.ID) || !slices.Contains(e.Audience, e.Owner) {
			return Store{}, bad
		}
		for i, id := range e.Audience {
			if !wire.ValidID(id) || i > 0 && e.Audience[i-1] >= id {
				return Store{}, bad
			}
		}
		key := Key{e.Owner, e.ID}
		if i, _ := s.find(key); i != len(s.records) {
			return Store{}, bad
		}
		s.records = append(s.records, record{Part{key, e.Fields}, e.Audience})
	}
	// Exact re-encoding also rejects duplicate, unknown, missing and mis-cased
	// members, noncanonical numbers, repaired Unicode, nulls and trailing data.
	encoded, err := s.Encode()
	if err != nil || !bytes.Equal(encoded, data) {
		return Store{}, bad
	}
	return s, nil
}
