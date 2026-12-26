//go:build bge_test

package exec

import "errors"

// TestStateHash returns the digest of the effective private frontier, including
// a test-only change at an anchor that has no corresponding journal entry.
// Call only from the tagged test authority under the match lock.
func TestStateHash(engine Engine) (digest string, err error) {
	defer func() {
		if recover() != nil {
			digest, err = "", errors.New("PROVIDER_FAULT")
		}
	}()
	e, ok := engine.(interface{ testStateHash() string })
	if !ok {
		return "", errors.New("UNSUPPORTED")
	}
	return e.testStateHash(), nil
}

func (e *engine[S]) testStateHash() string {
	require(e.head.Seq > 0, "missing test frontier")
	return e.hash(e.head)
}
