package paired

import (
	"bytes"
	"encoding/json"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/conformance"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/judge"
	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/gate/privacy"
	"bge.invalid/engine/wire"
)

// A certifying G1 unit commits the unmarked walk and the disposable marked
// walk together. Neither raw checkpoints nor private state enter the file.
type audit struct {
	Input   Seed
	Walk    evidence.Unit
	Privacy *evidence.Unit
}

func collect(a gate.Adapter, s Seed, check SetupCheck, observe func(play.Event)) (audit, error) {
	u, events := conformance.Capture(a, s.Setup, s.Seed)
	for _, e := range events {
		observe(e)
	}
	proof := audit{Input: s, Walk: u}
	if len(check.Partitions) > 0 {
		marked, parts, err := privacy.Bind(a, s.Setup)
		if err != nil || hash(parts) != hash(check.Partitions) {
			return audit{}, refused
		}
		probe := privacy.Capture
		if check.Review {
			probe = privacy.CaptureForReview
		}
		v := probe(marked, s.Setup, s.Seed, parts)
		proof.Privacy = &v
	}
	cfg, err := wire.Canonical(a.Setups[s.Setup])
	if err != nil || proof.verify(a.Game.ID, string(cfg), check) != nil {
		return audit{}, refused
	}
	return proof, nil
}

func (p audit) verify(game, cfg string, c SetupCheck) error {
	if judge.VerifyWalk(game, cfg, c.Creator, nil, bytesOf(p.Walk)) != nil {
		return refused
	}
	if len(c.Partitions) == 0 {
		if game != "DEMO" || p.Privacy != nil {
			return refused
		}
		return nil
	}
	if p.Privacy == nil {
		return refused
	}
	var parts []judge.Partition
	for _, k := range c.Partitions {
		parts = append(parts, judge.Partition(k))
	}
	if c.Review {
		return judge.CheckDisclosureWalk(game, cfg, c.Creator, parts, c.Disclosures, bytesOf(p.Privacy))
	}
	return judge.VerifyWalk(game, cfg, c.Creator, parts, bytesOf(p.Privacy))
}

func (m Manifest) unpackAudit(i int, b []byte) ([]byte, string, error) {
	if i < 0 || i >= len(m.Plan.Seeds) {
		return nil, "", refused
	}
	s := m.Plan.Seeds[i]
	if s.Setup < 0 || s.Setup >= len(m.Setups) || s.Setup >= len(m.Plan.Checks) {
		return nil, "", refused
	}
	p, segment, digest, err := readAudit(b, auditBounds)
	if err != nil || p.Input != s || p.verify(m.Plan.Game, m.Setups[s.Setup], m.Plan.Checks[s.Setup]) != nil || !p.matches(segment) {
		return nil, "", refused
	}
	// Native seals bind the exact compressed bytes. Compare the decoded
	// proof across OS toolchains so gzip version differences are harmless.
	return segment, digest, nil
}

// Join the replay evidence to every input, receipt and committed state of
// the ordinary stream. Synthetic leaf settlements never went to the host.
func (p audit) matches(segment []byte) bool {
	_, rest, ok := bytes.Cut(segment, []byte{'\n'})
	if !ok {
		return false
	}
	for _, r := range p.Walk.Rows {
		switch r.Kind {
		case "settle", "replay", "restore":
			continue
		}
		var line struct {
			Input   string `json:"inputDigest"`
			State   string `json:"stateHash"`
			Seq     int64
			Receipt string `json:"receiptDigest"`
		}
		b, next, ok := bytes.Cut(rest, []byte{'\n'})
		if !ok || json.Unmarshal(b, &line) != nil || line.Input != "sha256:"+bridge.Sum([]byte(r.Request)) || r.Seq > 0 && (line.Seq != r.Seq || line.State != r.A) {
			return false
		}
		var v struct {
			Receipt json.RawMessage `json:"receipt"`
		}
		if json.Unmarshal([]byte(r.Reply), &v) != nil {
			return false
		}
		if len(v.Receipt) > 0 && line.Receipt != "sha256:"+bridge.Sum(v.Receipt) {
			return false
		}
		rest = next
	}
	return bytes.Count(rest, []byte{'\n'}) == 1
}
