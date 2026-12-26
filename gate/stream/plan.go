package stream

import (
	"bge.invalid/engine/gate/trace/scope"

	"fmt"
	"slices"
)

const (
	c4PlanVersion   = "bge-c4-plan-v1"
	c4StreamVersion = "bge-c4-stream-v1"
)

type Failure struct {
	Seed, Step uint64
	Category   string
}

func (e Failure) Error() string {
	return fmt.Sprintf("seedIndex=%d step=%d category=%s", e.Seed, e.Step, e.Category)
}

type Plan struct {
	Format    string   `json:"format"`
	Mode      string   `json:"mode"`
	Game      string   `json:"game"`
	WireGame  string   `json:"wireGame"`
	Commit    string   `json:"gitCommit"`
	Arch      string   `json:"goarch"`
	Source    string   `json:"sourceDigest"`
	Candidate string   `json:"candidateDigest"`
	Rules     string   `json:"rulesDigest"`
	Config    string   `json:"configDigest"`
	Canon     string   `json:"canonVersion"`
	RNG       string   `json:"rngVersion"`
	Run       string   `json:"runId"`
	Seats     []string `json:"seats"`
	Policy    Policy   `json:"policy"`
	Seeds     []Seed   `json:"seeds"`
}

type Policy struct {
	Kind     string `json:"kind"`
	Version  string `json:"version"`
	Digest   string `json:"policyDigest"`
	Seed     string `json:"policySeedDigest"`
	Endpoint string `json:"endpoint"`
	Max      uint64 `json:"maxRows"`
}

type Seed struct {
	Seed   string   `json:"seedDigest"`
	Config string   `json:"configDigest"`
	Seats  []string `json:"seats"`
	Inputs []string `json:"inputDigests"`
}

type Header struct {
	Type      string   `json:"type"`
	Format    string   `json:"format"`
	Manifest  string   `json:"manifestFormat"`
	Plan      string   `json:"planSha256"`
	Run       string   `json:"runId"`
	Game      string   `json:"game"`
	WireGame  string   `json:"wireGame"`
	Commit    string   `json:"gitCommit"`
	Arch      string   `json:"goarch"`
	OS        string   `json:"goos"`
	Test      bool     `json:"testBuild"`
	Double    bool     `json:"double"`
	Source    string   `json:"sourceDigest"`
	Candidate string   `json:"candidateDigest"`
	Rules     string   `json:"rulesDigest"`
	Config    string   `json:"configDigest"`
	Canon     string   `json:"canonVersion"`
	RNG       string   `json:"rngVersion"`
	Policy    string   `json:"policyDigest"`
	Seats     []string `json:"seats"`
	Count     uint64   `json:"seedCount"`
}

type Start struct {
	Type  string `json:"type"`
	Index uint64 `json:"seedIndex"`
	Seed  string `json:"seedDigest"`
}

type Row struct {
	Type      string            `json:"type"`
	Index     uint64            `json:"seedIndex"`
	Step      uint64            `json:"step"`
	Kind      string            `json:"kind"`
	Input     string            `json:"inputDigest"`
	Seq       uint64            `json:"seq"`
	State     string            `json:"stateHash"`
	Counter   uint64            `json:"rngCounter"`
	Random    string            `json:"rngTraceDigest"`
	Decisions string            `json:"decisionsDigest"`
	Views     map[string]string `json:"viewHashes"`
	Events    map[string]string `json:"eventDigests"`
	Receipt   string            `json:"receiptDigest"`
	Head      string            `json:"headDigest"`
}

type End struct {
	Type     string `json:"type"`
	Index    uint64 `json:"seedIndex"`
	Rows     uint64 `json:"rowCount"`
	Steps    uint64 `json:"steps"`
	Endpoint string `json:"endpoint"`
}

type Footer struct {
	Type     string `json:"type"`
	Count    uint64 `json:"seedCount"`
	Rows     uint64 `json:"rowCount"`
	Manifest string `json:"manifestSha256"`
}

func (p Plan) Validate(mode string, catalog scope.Catalog) error {
	bad := func(category string) error { return Failure{0, 0, category} }
	if p.Format != c4PlanVersion || p.Mode != mode || len(p.Seeds) == 0 {
		return bad("plan")
	}
	if mode == "full" && len(p.Seeds) < 10000 {
		return bad("coverage")
	}
	if catalog == nil || !id.MatchString(p.Game) ||
		!id.MatchString(p.Arch) || !commit.MatchString(p.Commit) || p.Canon != "canon-v1" || p.RNG != "rng-v1" ||
		!hex64.MatchString(p.Run) || !digest.MatchString(p.Source) || !digest.MatchString(p.Candidate) || !digest.MatchString(p.Rules) {
		return bad("pins")
	}
	q := p.Policy
	if (q.Kind != "scripted" && q.Kind != "adaptive") || !id.MatchString(q.Version) || !digest.MatchString(q.Digest) ||
		!digest.MatchString(q.Seed) || (q.Endpoint != "terminal" && q.Endpoint != "slice_boundary") || q.Max < 2 {
		return bad("policy")
	}

	// Commit each position, including repeated setups. The union must never
	// be used as the expected roster for a row or a Terminal sample.
	type setup struct {
		Config string   `json:"configDigest"`
		Seats  []string `json:"seats"`
	}
	rotation := make([]setup, len(p.Seeds))
	var union []string
	known, seen := map[string]bool{}, map[string]bool{}
	for i, s := range p.Seeds {
		fail := func(field string) error { return Failure{uint64(i), 0, field} }
		if !digest.MatchString(s.Seed) || seen[s.Seed] {
			return fail("seed")
		}
		seen[s.Seed] = true
		if !digest.MatchString(s.Config) {
			return fail("config")
		}
		if len(s.Seats) == 0 {
			return fail("seats")
		}
		local := map[string]bool{}
		for _, seat := range s.Seats {
			if !id.MatchString(seat) || local[seat] {
				return fail("seats")
			}
			local[seat] = true
			if !known[seat] {
				union = append(union, seat)
				known[seat] = true
			}
		}
		rotation[i] = setup{s.Config, s.Seats}
		if q.Kind == "scripted" && (len(s.Inputs) < 2 || uint64(len(s.Inputs)) > q.Max) || q.Kind == "adaptive" && len(s.Inputs) != 0 {
			return fail("inputs")
		}
		for j, in := range s.Inputs {
			if !digest.MatchString(in) {
				return Failure{uint64(i), uint64(j), "input"}
			}
		}
	}
	if !slices.Equal(union, p.Seats) {
		return bad("seats")
	}
	ids := make([]string, len(rotation))
	for i, s := range rotation {
		ids[i] = s.Config
	}
	game, inv := catalog.Resolve(p.Game)
	if !inv.Allows(game, p.WireGame, mode, ids) {
		return bad("pins")
	}
	if hash(rotation) != p.Config {
		return bad("config")
	}
	return nil
}

func (p Plan) Header(os, planSHA string) Header {
	return Header{Type: "header", Format: c4StreamVersion, Manifest: manifestVersion, Plan: planSHA,
		Run: p.Run, Game: p.Game, WireGame: p.WireGame, Commit: p.Commit, Arch: p.Arch, OS: os, Test: true, Double: false,
		Source: p.Source, Candidate: p.Candidate, Rules: p.Rules, Config: p.Config, Canon: p.Canon, RNG: p.RNG,
		Policy: p.Policy.Digest, Seats: p.Seats, Count: uint64(len(p.Seeds))}
}
