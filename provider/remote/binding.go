//go:build !bge_test

package remote

import "bge.invalid/engine/kernel/exec"

type boundEngine = exec.Engine
type binding struct{}

func (binding) provider(g *game) *game { return g }
