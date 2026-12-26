package gate

import (
	"errors"
	"math"
	"slices"
)

const MaxSeeds = 100000

// Schedule splits the total budget across setups. Gate-v1 defines a Cartesian
// product, so each setup gets its own unchanged bundle for each gate.
func (a Adapter) Schedule(count int) ([][]uint64, error) {
	bad := errors.New("invalid gate schedule")
	if len(a.Setups) == 0 || count < 1 || count > MaxSeeds {
		return nil, bad
	}
	groups := make([][]uint64, len(a.Setups))
	for i := range a.Setups {
		if _, err := a.Creator(i); err != nil {
			return nil, err
		}
	}
	if len(a.Game.GateSchedule) == 0 {
		for n := range count {
			i := n % len(groups)
			groups[i] = append(groups[i], uint64(n))
		}
		return groups, nil
	}
	// The independent schedule can start at a nonzero seed, interleave
	// configurations or assign uneven blocks. Take overrides in seed order.
	type trial struct{ seed, setup int }
	var all []trial
	for i, r := range a.Game.GateSchedule {
		if r.First < 0 || r.Stride < 1 || r.Count < 1 || r.Count > MaxSeeds-len(all) || (r.Count-1) > (math.MaxInt-r.First)/r.Stride {
			return nil, bad
		}
		for j := range r.Count {
			all = append(all, trial{r.First + j*r.Stride, i})
		}
	}
	if len(all) < count {
		return nil, bad
	}
	slices.SortFunc(all, func(a, b trial) int { return a.seed - b.seed })
	for i, v := range all {
		if i > 0 && all[i-1].seed == v.seed {
			return nil, bad
		}
		if i < count {
			groups[v.setup] = append(groups[v.setup], uint64(v.seed))
		}
	}
	return groups, nil
}
