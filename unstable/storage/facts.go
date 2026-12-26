package storage

import (
	"encoding/json"

	"bge.invalid/engine/kernel/wire"
)

// Only the envelope is shared. The pinned Provider owns each body schema.
type fact struct {
	Kind     string          `json:"kind"`
	Ver      int64           `json:"ver"`
	RuleRef  wire.Refs       `json:"ruleRef"`
	Audience []string        `json:"audience"`
	Body     json.RawMessage `json:"body"`
}

// decode already verified canon-v1 (including unique keys, integer bounds
// and the opaque bodies) in the private envelope. Require the five exact
// names here without parsing and re-encoding every body a second time.
func validFacts(raw json.RawMessage) bool {
	var facts []map[string]json.RawMessage
	if json.Unmarshal(raw, &facts) != nil || facts == nil {
		return false
	}
	for _, fields := range facts {
		f := fact{Body: fields["body"]}
		if len(fields) != 5 || json.Unmarshal(fields["kind"], &f.Kind) != nil ||
			json.Unmarshal(fields["ver"], &f.Ver) != nil || json.Unmarshal(fields["ruleRef"], &f.RuleRef) != nil ||
			json.Unmarshal(fields["audience"], &f.Audience) != nil || f.Audience == nil {
			return false
		}
		if !wire.ValidID(f.Kind) || f.Ver <= 0 || len(f.RuleRef) == 0 || len(f.Body) == 0 || f.Body[0] != '{' {
			return false
		}
		seen := make(map[string]bool, len(f.RuleRef))
		for _, ref := range f.RuleRef {
			if seen[ref] || !wire.ValidRef(ref) {
				return false
			}
			seen[ref] = true
		}
		for i, seat := range f.Audience {
			if !wire.ValidID(seat) || i > 0 && f.Audience[i-1] >= seat {
				return false
			}
		}
	}
	return true
}
