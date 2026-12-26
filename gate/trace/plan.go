package trace

import (
	"bge.invalid/engine/gate/trace/scope"

	"encoding/json"
	"slices"
)

const manifestFormat = "bge-r1-replay-manifest-v1"

// Metadata comes from the trusted freeze, local setup, policy and checked
// host handshake. ConfigDigest covers the rotation and Seats its stable union.
type Metadata struct {
	PlanSHA256, RunID, Game, WireGame, GitCommit, GOOS, GOARCH string
	SourceDigest, CandidateDigest, RulesDigest, ConfigDigest   string
	CanonVersion, RNGVersion, PolicyDigest, PolicySeedDigest   string
	Seats                                                      []string
	TestBuild, Double                                          bool
}

type pins struct {
	RunID           string   `json:"runId"`
	Game            string   `json:"game"`
	WireGame        string   `json:"wireGame"`
	GitCommit       string   `json:"gitCommit"`
	GOARCH          string   `json:"goarch"`
	SourceDigest    string   `json:"sourceDigest"`
	CandidateDigest string   `json:"candidateDigest"`
	RulesDigest     string   `json:"rulesDigest"`
	ConfigDigest    string   `json:"configDigest"`
	CanonVersion    string   `json:"canonVersion"`
	RNGVersion      string   `json:"rngVersion"`
	Seats           []string `json:"seats"`
}

type plan struct {
	pins
	Format string `json:"format"`
	Mode   string `json:"mode"`
	Policy struct {
		Kind       string `json:"kind"`
		Version    string `json:"version"`
		Digest     string `json:"policyDigest"`
		SeedDigest string `json:"policySeedDigest"`
		Endpoint   string `json:"endpoint"`
		MaxRows    int64  `json:"maxRows"`
	} `json:"policy"`
	Seeds []seed `json:"seeds"`
}

// The field order is canon-v1. Both contents use only ASCII IDs and digests.
type setup struct {
	ConfigDigest string   `json:"configDigest"`
	Seats        []string `json:"seats"`
}

type seed struct {
	setup
	Digest string   `json:"seedDigest"`
	Inputs []string `json:"inputDigests"`
}

func roster(seats []string) bool {
	seen := map[string]bool{}
	for _, s := range seats {
		if !id.MatchString(s) || seen[s] {
			return false
		}
		seen[s] = true
	}
	return len(seats) > 0
}

func (p *plan) validate(raw []byte, m Metadata, catalog scope.Catalog) bool {
	if len(raw) > 64<<20 || fileHash(raw) != m.PlanSHA256 || !closed(raw, p) ||
		p.Format != "bge-c4-plan-v1" || !m.TestBuild || m.Double ||
		(m.GOOS != "linux" && m.GOOS != "windows") || !id.MatchString(p.Game) ||
		catalog == nil ||
		!id.MatchString(p.GOARCH) || !commitID.MatchString(p.GitCommit) ||
		p.CanonVersion != "canon-v1" || p.RNGVersion != "rng-v1" || !hex64.MatchString(p.RunID) ||
		!digests(p.SourceDigest, p.CandidateDigest, p.RulesDigest, p.ConfigDigest) {
		return false
	}
	if p.Game != m.Game || p.WireGame != m.WireGame || p.GitCommit != m.GitCommit ||
		p.GOARCH != m.GOARCH || p.RunID != m.RunID || p.SourceDigest != m.SourceDigest ||
		p.CandidateDigest != m.CandidateDigest || p.RulesDigest != m.RulesDigest ||
		p.ConfigDigest != m.ConfigDigest || p.CanonVersion != m.CanonVersion || p.RNGVersion != m.RNGVersion ||
		!slices.Equal(p.Seats, m.Seats) || len(p.Seeds) == 0 {
		return false
	}
	switch p.Mode {
	case "fixture", "smoke":
	case "full":
		if len(p.Seeds) < 10000 {
			return false
		}
	default:
		return false
	}
	policy := p.Policy
	if !id.MatchString(policy.Version) || !digests(policy.Digest, policy.SeedDigest) ||
		policy.Digest != m.PolicyDigest || policy.SeedDigest != m.PolicySeedDigest ||
		(policy.Endpoint != "terminal" && policy.Endpoint != "slice_boundary") || policy.MaxRows < 2 ||
		(policy.Kind != "adaptive" && policy.Kind != "scripted") {
		return false
	}
	seen, used := map[string]bool{}, map[string]bool{}
	var union []string
	rotation := make([]setup, len(p.Seeds))
	for i, s := range p.Seeds {
		if !digests(s.Digest, s.ConfigDigest) || seen[s.Digest] || !roster(s.Seats) ||
			!digests(s.Inputs...) || int64(len(s.Inputs)) > policy.MaxRows ||
			(policy.Kind == "adaptive" && len(s.Inputs) != 0) ||
			(policy.Kind == "scripted" && len(s.Inputs) < 2) {
			return false
		}
		seen[s.Digest] = true
		rotation[i] = s.setup
		for _, seat := range s.Seats {
			if !used[seat] {
				union = append(union, seat)
				used[seat] = true
			}
		}
	}
	b, err := json.Marshal(rotation)
	game, inv := catalog.Resolve(p.Game)
	return admitted(inv, game, p.WireGame, p.Mode, rotation) && err == nil && p.ConfigDigest == digest(b) && slices.Equal(p.Seats, union)
}

func (s seed) matches(config object) bool {
	seats, ok := config["seats"].([]any)
	if !ok || len(seats) != len(s.Seats) {
		return false
	}
	for i, seat := range s.Seats {
		if seats[i] != seat {
			return false
		}
	}
	return digest(appendCanon(nil, config)) == s.ConfigDigest
}

func seedDigest(seedHex string) string {
	return digest([]byte(`"` + seedHex + `"`))
}

func admitted(inv scope.Inventory, game, wire, mode string, rotation []setup) bool {
	ids := make([]string, len(rotation))
	for i, s := range rotation {
		ids[i] = s.ConfigDigest
	}
	return inv.Allows(game, wire, mode, ids)
}
