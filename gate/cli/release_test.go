//go:build !bge_test

package cli

import (
	"bytes"
	"strings"
	"testing"

	"bge.invalid/engine/examples/demo"
)

func TestCertifyRequiresTaggedBuild(t *testing.T) {
	var out bytes.Buffer
	if Run([]string{"certify", "--game", "DEMO"}, &out, "", demo.Game()) != 2 || !strings.Contains(out.String(), "-tags=bge_test") {
		t.Fatal(&out)
	}
}

func TestOrdinary(t *testing.T) {
	check(t, "TESTGAME", "privacy", "", "unavailable", "bge_test")
	check(t, "DEMO", "invariants", "", "partial", "crash-requires-bge_test")
	if run([]string{"privacy", "--game", "TESTGAME", "--mutant", "view"}) != 2 {
		t.Fatal("test switch available")
	}
}
