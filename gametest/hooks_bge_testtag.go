//go:build bge_test

package gametest

import (
	"errors"
	"slices"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/unstable/host"
)

type hooks struct {
	point   string
	samples []sample
}
type sample struct {
	count    int
	observer string
	seed     [32]byte
	hash     string
}

func (h hooks) clone() hooks { return hooks{samples: slices.Clone(h.samples)} }
func (h hooks) sampled(count int) bool {
	return len(h.samples) > 0 && h.samples[len(h.samples)-1].count == count
}
func (h hooks) reapply(m *Match) error {
	for _, s := range h.samples {
		if s.count != len(m.log.steps) {
			continue
		}
		result, err := exec.TestResample(m.engine, s.observer, s.seed)
		hash, hashErr := TestStateHash(m)
		if err != nil || !result.WitnessedChange || hashErr != nil || hash != s.hash {
			return errors.New("sample diverged")
		}
	}
	return nil
}

// TestStateHash includes changes made by the tagged sampler.
func TestStateHash(m *Match) (string, error) { return exec.TestStateHash(m.engine) }

// TestResample applies a sample on a disposable branch. Pass Seed to set
// the sample's randomness independently of the game draw stream.
func TestResample(m *Match, observer string, seed Option) (exec.TestSample, error) {
	var cfg settings
	seed.apply(&cfg)
	result, err := exec.TestResample(m.engine, observer, cfg.seed)
	if err == nil && result.WitnessedChange {
		hash, e := TestStateHash(m)
		if e != nil {
			return exec.TestSample{}, e
		}
		count := len(m.log.steps)
		m.hooks.samples = append(m.hooks.samples, sample{count, observer, cfg.seed, hash})
		if count == m.cache.count {
			m.cache = checkpoint{}
		}
	}
	return result, err
}

// TestCrashAt simulates loss at a host crash point. Restart to recover.
// An interrupted append is absent. Synced and later writes survive, including
// cache failures. For actual process exit and file damage use the host twin.
func TestCrashAt(m *Match, point string) error {
	if m.suspended || !host.TestValidCrashPoint(point) {
		return errors.New("invalid crash point")
	}
	m.hooks.point = point
	return nil
}
func (h hooks) crash(p string) bool { return h.point == p }
func (h hooks) checkpointCrash() bool {
	return h.point == "checkpoint" || h.point == "cache-write" || h.point == "cache-replace"
}
