package wire_test

import (
	"encoding/json"
	"testing"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

func TestCanonPrivate(t *testing.T) {
	for _, v := range exec.CanonTestPrivate() {
		wire.CanonTestParent(t, v)
	}
	good := json.RawMessage(`{"a":0}`)
	wire.CanonTestParity(t, exec.CanonTestHead(good, good))
	for _, bad := range []json.RawMessage{nil, {}, []byte(`{"z":1,"z":2}`), []byte(`"\uDC00"`), []byte("-0")} {
		for _, v := range []any{exec.CanonTestHead(bad, good), exec.CanonTestHead(good, bad)} {
			wire.CanonTestParity(t, v)
			if _, err := wire.Canonical(v); err == nil {
				t.Fatal("accepted malformed frontier")
			}
		}
	}
}
