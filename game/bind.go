package game

import (
	"bge.invalid/engine/internal/stateproof"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/toolkit/im"
)

// Bind creates a registration. Only the engine's whole-type proof can
// enable sharing of decoded inputs. Privacy never changes this decision.
func Bind[S any](provider Provider[S], versions Versions, privacy string) Factory {
	if im.ProofOf[S]() != nil {
		return exec.Bind(provider, versions, privacy)
	}
	return exec.BindProven(provider, versions, privacy, stateproof.Proven[S]())
}
