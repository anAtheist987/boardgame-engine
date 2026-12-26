//go:build !bge_test

package testgame

import "bge.invalid/engine/wire"

type faults struct{}

func (faults) fault(string) bool                                  { return false }
func (faults) drift() int64                                       { return 0 }
func (faults) previewTarget(s string) string                      { return s }
func (faults) marker(string) string                               { return "" }
func (faults) alterView(State, string, wire.Fields)               {}
func (faults) alterPage(State, string, *string, *wire.ActionNode) {}
