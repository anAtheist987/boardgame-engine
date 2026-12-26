package wire_test

import (
	"encoding/json"
	"testing"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

func TestCanonParents(t *testing.T) {
	for _, v := range []any{
		kernel.Attempt{}, kernel.Row{}, kernel.Window{}, kernel.Decision{}, kernel.Issued{},
		kernel.Issuer{}, kernel.Versions{}, exec.Fact{}, exec.Step{},
	} {
		wire.CanonTestParent(t, v)
	}
	good := json.RawMessage("null")
	base := exec.Step{Facts: good, Random: good, Issued: good, Projections: good}
	wire.CanonTestParity(t, base)
	for _, bad := range []json.RawMessage{nil, {}, []byte(`{"a":1,"a":2}`), []byte(`"\uD800"`), []byte("1e1")} {
		for i := 0; i < 4; i++ {
			step := base
			fields := []*json.RawMessage{&step.Facts, &step.Random, &step.Issued, &step.Projections}
			*fields[i] = bad
			wire.CanonTestParity(t, step)
			if _, err := wire.Canonical(step); err == nil {
				t.Fatalf("invalid Step field %d accepted", i)
			}
		}
		wire.CanonTestParity(t, []exec.Fact{{Body: good}, {Body: bad}})
	}
}
