//go:build bge_test

package exec

// TestEngine lets adapters promote just the kernel's private probes.
// Operators still enter through TestStateHash and TestResample under lock.
type TestEngine interface {
	Engine
	testStateHash() string
	testResample(string, [32]byte) (TestSample, error)
}
