package paired

import (
	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
)

// Proposal includes freshly observed identities on both sides and the
// complete ordered manifest, including the unexecuted suffix. Parent is
// the digest of the last closed return. First Attempt equals Manifest.Job.
type Proposal struct {
	Manifest        Manifest
	Attempt, Parent string
	Windows, Linux  int
}
type Window struct{ Windows, Linux, Limit int }

// Authority must independently review the entire native history, map the
// parent to its own approved seal and durably consume the sole successor.
// On any uncertainty it must return an error. A nil Authority refuses.
type Authority interface {
	Reserve(Proposal) (Window, error)
}

type Dispatch struct {
	Proposal Proposal
	Window   Window
}

// Return retains each worker's launch observation and final closed snapshot.
// A held side repeats the prior snapshot and has no launch observation.
type Return struct {
	Attempt, Parent, Manifest string
	Window                    Window
	Windows, Linux            Snapshot
}

type Snapshot struct {
	Native            run.Observation
	Archive, Terminal string
}

func (p Proposal) check(w Window) error {
	m := p.Manifest
	if m.validate() != nil || !bridge.HashRE.MatchString(p.Attempt) ||
		p.Windows != w.Windows || p.Linux != w.Linux || min(w.Windows, w.Linux) < 0 ||
		max(w.Windows, w.Linux) > w.Limit || min(w.Windows, w.Linux) >= w.Limit || w.Limit > len(m.Plan.Seeds) {
		return refused
	}
	if p.Parent == "" {
		if p.Attempt != m.Job || w.Windows != 0 || w.Linux != 0 {
			return refused
		}
	} else if !bridge.HashRE.MatchString(p.Parent) || p.Attempt == m.Job {
		return refused
	}
	// No worker may cross the bound until both prefixes have returned.
	if min(w.Windows, w.Linux) < m.Plan.Prefix {
		if w.Limit != m.Plan.Prefix {
			return refused
		}
	} else if w.Limit != len(m.Plan.Seeds) {
		return refused
	}
	return nil
}

func authorize(p Proposal, a Authority) (Dispatch, error) {
	if a == nil {
		return Dispatch{}, refused
	}
	// A callback cannot rewrite the caller's plan via shared slice storage.
	var copy Proposal
	if !bridge.Canonical(bytesOf(p), &copy) {
		return Dispatch{}, refused
	}
	w, err := a.Reserve(copy)
	if err != nil || p.check(w) != nil {
		return Dispatch{}, refused
	}
	return Dispatch{p, w}, nil
}
