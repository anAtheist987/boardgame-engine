package paired

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/privacy"
	"bge.invalid/engine/gate/trace/scope"
	"bge.invalid/engine/wire"
)

const (
	CertifyCount = 10000
	barrier      = 21
)

type SetupCheck struct {
	Creator     string
	Partitions  []evidence.Partition
	Review      bool     `json:",omitempty"`
	Disclosures []string `json:",omitempty"`
}

func setupCheck(a gate.Adapter, i int) (SetupCheck, error) {
	creator, err := a.Creator(i)
	if err != nil {
		return SetupCheck{}, err
	}
	if a.Game.ID == "DEMO" && len(a.Setups[i].Seats) == 1 && !privacy.Registered(a) {
		return SetupCheck{Creator: creator}, nil
	}
	_, parts, err := privacy.Bind(a, i)
	labels, review := privacy.Disclosures(a, i)
	check := SetupCheck{Creator: creator, Partitions: parts, Review: review, Disclosures: labels}
	if err != nil || !check.validLabels(a.Setups[i]) {
		return SetupCheck{}, fmt.Errorf("register a marked twin with owner and observer witnesses for setup %d in Game.GatePrivacy", i)
	}
	return check, nil
}

func (c SetupCheck) validLabels(cfg wire.Config) bool {
	labels := map[string]bool{}
	if len(cfg.Seats) < 2 && len(c.Disclosures) == 0 || !c.Review && len(c.Disclosures) > 0 {
		return false
	}
	for _, p := range c.Partitions {
		labels[p.Label] = true
	}
	for _, label := range c.Disclosures {
		if !wire.ValidID(label) || labels[label] {
			return false
		}
		labels[label] = true
	}
	return true
}

// CertificationPlan expands the registered reference rotation in seed order.
// Repeat a short profile in disjoint seed spans, preserving its offsets,
// weighting, creators and setup order. Never silently omit a configuration.
func CertificationPlan(a gate.Adapter) (Plan, scope.Inventory, error) {
	bad := errors.New("provide a complete seed schedule covering every registered setup")
	p := Plan{Version: Version, Game: a.Game.ID, Policy: Policy, WindowsWidth: 4, LinuxWidth: 4, Prefix: barrier}
	entry := scope.Entry{ID: p.Game, Modes: []string{"smoke"}}
	if len(a.Setups) == 0 || len(a.Setups) > CertifyCount || a.Script != nil {
		return Plan{}, nil, bad
	}
	count := 0
	for _, r := range a.Game.GateSchedule {
		if r.Count < 1 || r.Count > gate.MaxSeeds-count {
			return Plan{}, nil, bad
		}
		count += r.Count
	}
	if count == 0 {
		count = CertifyCount
	}
	groups, err := a.Schedule(min(count, CertifyCount))
	if err != nil {
		return Plan{}, nil, bad
	}
	for i, seeds := range groups {
		if len(seeds) == 0 {
			return Plan{}, nil, bad
		}
		cfg, err := wire.Canonical(a.Setups[i])
		if err != nil {
			return Plan{}, nil, bad
		}
		entry.Setups = append(entry.Setups, "sha256:"+bridge.Sum(cfg))
		check, err := setupCheck(a, i)
		if err != nil {
			return Plan{}, nil, err
		}
		p.Checks = append(p.Checks, check)
		for _, s := range seeds {
			p.Seeds = append(p.Seeds, Seed{i, s})
		}
	}
	slices.SortFunc(p.Seeds, func(x, y Seed) int { return int(x.Seed) - int(y.Seed) })
	span := p.Seeds[len(p.Seeds)-1].Seed - p.Seeds[0].Seed + 1
	for i := 0; len(p.Seeds) < CertifyCount; i++ {
		next := p.Seeds[i]
		if next.Seed > math.MaxUint64-span {
			return Plan{}, nil, bad
		}
		next.Seed += span
		p.Seeds = append(p.Seeds, next)
	}
	return p, scope.Inventory{entry}, nil
}

func (m Manifest) validChecks() bool {
	p := m.Plan
	if len(p.Checks) != len(m.Setups) || len(p.Seeds) != CertifyCount || p.Prefix != barrier || p.WindowsWidth != 4 || p.WindowsDelayMS != 0 {
		return false
	}
	used := make(map[int]bool)
	for _, s := range p.Seeds {
		used[s.Setup] = true
	}
	for i, c := range p.Checks {
		var cfg wire.Config
		if !used[i] || !bridge.Canonical([]byte(m.Setups[i]), &cfg) || !slices.Contains(cfg.Seats, c.Creator) {
			return false
		}
		if len(c.Partitions) == 0 {
			if p.Game != "DEMO" || len(cfg.Seats) != 1 || c.Review || len(c.Disclosures) > 0 {
				return false
			}
			continue
		}
		if !c.validLabels(cfg) {
			return false
		}
		for j, k := range c.Partitions {
			if !slices.Contains(cfg.Seats, k.Owner) || !wire.ValidID(k.Label) || k.Token == "" {
				return false
			}
			for _, prior := range c.Partitions[:j] {
				if prior.Token == k.Token || prior.Label == k.Label {
					return false
				}
			}
		}
	}
	return true
}
