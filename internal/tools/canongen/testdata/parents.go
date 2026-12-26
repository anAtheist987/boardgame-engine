// Only injected with the test overlay. Private exec records cannot otherwise
// be constructed from wire tests because exec imports wire.
package exec

import "encoding/json"

func CanonTestPrivate() []any {
	return []any{batch{}, checkpoint{}, evidence{}, frontier{}, observation{}, projection{}}
}

func CanonTestHead(state, back json.RawMessage) any {
	return checkpoint{Head: frontier{State: state, Back: []json.RawMessage{json.RawMessage("null"), back}}}
}
