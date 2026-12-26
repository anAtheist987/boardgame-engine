//go:build !bge_test

package gametest

type hooks struct{}

func (hooks) crash(string) bool     { return false }
func (hooks) checkpointCrash() bool { return false }
func (hooks) clone() hooks          { return hooks{} }
func (hooks) sampled(int) bool      { return false }
func (hooks) reapply(*Match) error  { return nil }
