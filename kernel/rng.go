// Package kernel contains deterministic match primitives. The authority alone
// handles RNG values, private records and version pins.
package kernel

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"slices"
	"strconv"

	"bge.invalid/engine/kernel/wire"
)

const RNGVersion = "rng-v1"

// RNG has value semantics. Draw only on a candidate's copy. The authority
// supplies a private seed and a position (zero for a new match).
type RNG struct {
	seed    [32]byte
	counter uint64
}

func NewRNG(seed [32]byte, counter uint64) RNG { return RNG{seed, counter} }

func (r RNG) Counter() uint64 { return r.counter }

// Attempt is private replay evidence. Full-width unsigned integers are
// decimal strings in canon-v1. Result is absent on a rejected sample.
type Attempt struct {
	Counter  string    `json:"counter"`
	Bound    wire.Pos  `json:"bound"`
	Raw      string    `json:"raw"`
	Accepted bool      `json:"accepted"`
	Result   *wire.Nat `json:"result,omitempty"`
	RuleRef  wire.Refs `json:"ruleRef"`
}

// Draw samples [0,bound), tracing every attempt. Failure leaves r unchanged.
func (r *RNG) Draw(bound wire.Pos, refs wire.Refs) (wire.Nat, []Attempt, error) {
	if bound < 1 || bound > wire.MaxInt || !ValidRefs(refs) {
		return 0, nil, errors.New("invalid draw")
	}
	var input [40]byte
	copy(input[:], r.seed[:])
	n := uint64(bound)
	threshold := -n % n // unsigned subtraction gives (2^64 - n) mod n
	var trace []Attempt
	for i := r.counter; i != ^uint64(0); i++ {
		binary.BigEndian.PutUint64(input[32:], i)
		digest := sha256.Sum256(input[:])
		x := binary.BigEndian.Uint64(digest[:8])
		a := Attempt{Counter: strconv.FormatUint(i, 10), Bound: bound, Raw: strconv.FormatUint(x, 10),
			Accepted: x >= threshold, RuleRef: slices.Clone(refs)}
		if a.Accepted {
			v := wire.Nat(x % n)
			a.Result = &v
			r.counter = i + 1
			return v, append(trace, a), nil
		}
		trace = append(trace, a)
	}
	return 0, nil, errors.New("rng exhausted")
}
