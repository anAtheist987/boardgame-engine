// Package trace freezes independent J inputs into a private adaptive C4 plan.
package trace

import (
	"bytes"
	"encoding/json"
	"errors"

	"bge.invalid/engine/gate/trace/scope"
	"bge.invalid/engine/wire"
)

// Spec is reconstructed from local pins and ordered setups before each capture.
type Spec struct {
	Mode, Game, GitCommit, GOARCH                 string
	SourceDigest, CandidateDigest, RulesDigest    string
	PolicyVersion, PolicyDigest, PolicySeedDigest string
	Endpoint                                      string
	MaxRows                                       int64
	RunID                                         string
	Seeds                                         []Seed
}

// Seed binds one private J seed string to its creation config and setup order.
type Seed struct {
	SeedHex, ConfigDigest string
	Seats                 []string
}

const maxBytes = 64 << 20

var (
	errSize     = errors.New("plan size")
	errEncoding = errors.New("plan encoding")
)

func (s Spec) validate(inv scope.Inventory, wireGame string) error {
	switch s.Mode {
	case "full":
		if !inv.Allows(wireGame, wireGame, s.Mode, nil) {
			return errors.New("full game")
		}
		if len(s.Seeds) < 10000 {
			return errors.New("full corpus")
		}
	case "smoke", "fixture":
	default:
		return errors.New("mode")
	}
	if !wire.ValidID(s.Game) || !wire.ValidID(wireGame) {
		return errors.New("game")
	}
	if !commitID.MatchString(s.GitCommit) || !id.MatchString(s.GOARCH) {
		return errors.New("candidate identity")
	}
	if !digestID.MatchString(s.SourceDigest) || !digestID.MatchString(s.CandidateDigest) || !digestID.MatchString(s.RulesDigest) {
		return errors.New("candidate pins")
	}
	if !id.MatchString(s.PolicyVersion) || !digestID.MatchString(s.PolicyDigest) || !digestID.MatchString(s.PolicySeedDigest) {
		return errors.New("policy pins")
	}
	if s.Endpoint != "terminal" && s.Endpoint != "slice_boundary" {
		return errors.New("endpoint")
	}
	if s.MaxRows < 2 || s.MaxRows > 1<<53-1 {
		return errors.New("row bound")
	}
	if !hex64.MatchString(s.RunID) {
		return errors.New("run ID")
	}
	if len(s.Seeds) == 0 {
		return errors.New("empty corpus")
	}
	return nil
}

// encoding/json sorts map keys. Keep struct fields in canon-v1 key order.
// Validated strings are ASCII without JSON or HTML escapes.

type plannedSeed struct {
	ConfigDigest string   `json:"configDigest"`
	InputDigests []string `json:"inputDigests"`
	Seats        []string `json:"seats"`
	SeedDigest   string   `json:"seedDigest"`
}

// Build returns the complete canon-v1 file, without a final newline.
func Build(spec Spec, catalog scope.Catalog) ([]byte, error) {
	if catalog == nil {
		return nil, errors.New("game")
	}
	wireGame, inv := catalog.Resolve(spec.Game)
	if err := spec.validate(inv, wireGame); err != nil {
		return nil, err
	}
	// Bound work before marshaling even for a huge repeated roster. Count only
	// the two digests per seed and quoted seat IDs here, then check exact bytes.
	const digestBytes = 2 * (len("sha256:") + 64)
	if len(spec.Seeds) > maxBytes/digestBytes {
		return nil, errSize
	}
	remaining := maxBytes - len(spec.Seeds)*digestBytes
	seen := make(map[string]bool)
	// The last seed index distinguishes a repeat within one roster from a
	// returning seat in a later setup. First appearances establish union order.
	lastSeed := make(map[string]int)
	var union []string
	rotation := make([]setup, len(spec.Seeds))
	seeds := make([]plannedSeed, len(spec.Seeds))
	for i, s := range spec.Seeds {
		if !hex64.MatchString(s.SeedHex) || seen[s.SeedHex] {
			return nil, errors.New("seed")
		}
		seen[s.SeedHex] = true
		if !digestID.MatchString(s.ConfigDigest) {
			return nil, errors.New("setup digest")
		}
		if len(s.Seats) == 0 {
			return nil, errors.New("empty roster")
		}
		for _, seat := range s.Seats {
			last, known := lastSeed[seat]
			if !id.MatchString(seat) || (known && last == i) {
				return nil, errors.New("seat")
			}
			remaining -= len(seat) + 2
			if remaining < 0 {
				return nil, errSize
			}
			lastSeed[seat] = i
			if !known {
				union = append(union, seat)
			}
		}
		rotation[i] = setup{s.ConfigDigest, s.Seats}
		// Lowercase hex needs no escaping. Hash the JSON string, including quotes.
		seeds[i] = plannedSeed{s.ConfigDigest, []string{}, s.Seats, digest([]byte(`"` + s.SeedHex + `"`))}
	}
	if !admitted(inv, wireGame, wireGame, spec.Mode, rotation) {
		return nil, errors.New("game")
	}
	configs, err := json.Marshal(rotation)
	if err != nil {
		return nil, errEncoding
	}
	plan, err := json.Marshal(map[string]any{
		"format": "bge-c4-plan-v1", "mode": spec.Mode,
		"game": spec.Game, "wireGame": wireGame,
		"gitCommit": spec.GitCommit, "goarch": spec.GOARCH,
		"sourceDigest": spec.SourceDigest, "candidateDigest": spec.CandidateDigest,
		"rulesDigest": spec.RulesDigest, "configDigest": digest(configs),
		"canonVersion": "canon-v1", "rngVersion": "rng-v1",
		"runId": spec.RunID, "seats": union, "seeds": seeds,
		"policy": map[string]any{
			"kind": "adaptive", "version": spec.PolicyVersion,
			"policyDigest": spec.PolicyDigest, "policySeedDigest": spec.PolicySeedDigest,
			"endpoint": spec.Endpoint, "maxRows": spec.MaxRows,
		},
	})
	if err != nil {
		return nil, errEncoding
	}
	if len(plan) > maxBytes {
		return nil, errSize
	}
	return plan, nil
}

// Verify checks the exact frozen bytes against an independently supplied Spec.
// Never parse the file to discover expected pins, ordering or framing.
func Verify(plan []byte, spec Spec, inv scope.Catalog) error {
	if len(plan) > maxBytes {
		return errSize
	}
	want, err := Build(spec, inv)
	if err != nil {
		return err
	}
	if !bytes.Equal(plan, want) {
		return errors.New("plan mismatch")
	}
	return nil
}
