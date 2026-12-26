package secret

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/im"
)

type snapshot struct {
	Version int     `json:"v"`
	Records []entry `json:"records"`
}
type entry struct {
	Owner    wire.ID   `json:"owner"`
	ID       wire.ID   `json:"id"`
	Fields   fields    `json:"fields"`
	Audience []wire.ID `json:"audience"`
}

// Decode into the three wire scalar types directly. Decoding through any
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
// Embed as json.RawMessage when building a larger canonical snapshot.
func (s Store) Encode() ([]byte, error) {
	state := snapshot{Version: 1, Records: make([]entry, s.records.Len())}
	for i, r := range s.records.All() {
		state.Records[i] = entry{r.key.Owner, r.key.ID, r.copyPart().Fields, r.audience.Slice()}
	}
	return wire.Canonical(state)
}

// Decode accepts exactly a versioned canonical private checkpoint. It does
// not issue disclosures. A Provider must separately verify its game catalog.
func Decode(data []byte) (Store, error) {
	bad := errors.New("invalid private store checkpoint")
	var state snapshot
	if json.Unmarshal(data, &state) != nil || state.Version != 1 {
		return Store{}, bad
	}
	records := make([]record, 0, len(state.Records))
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
		if len(records) > 0 && compare(records[len(records)-1].key, key) >= 0 {
			return Store{}, bad
		}
		r, err := makeRecord(key, e.Fields, im.SetFrom(e.Audience))
		if err != nil {
			return Store{}, bad
		}
		records = append(records, r)
	}
	s := Store{im.VecFrom(records)}
	// Exact re-encoding also rejects duplicate, unknown, missing and mis-cased
	// members, noncanonical numbers, repaired Unicode, nulls and trailing data.
	encoded, err := s.Encode()
	if err != nil || !bytes.Equal(encoded, data) {
		return Store{}, bad
	}
	return s, nil
}
