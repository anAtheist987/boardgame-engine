package kernel

import "bge.invalid/engine/kernel/wire"

const CanonVersion = "canon-v1"

// Versions identifies the immutable builds and formats of a match. Config
// is the canon-v1 digest of the creation config. Fields mirror journal pins.
type Versions struct {
	Game          string `json:"game"`
	GameBuild     string `json:"gameBuild"`
	ProviderBuild string `json:"providerBuild"`
	Data          string `json:"data"`
	Index         string `json:"index"`
	Ledger        string `json:"ledger"`
	Config        string `json:"config"`
	Storage       string `json:"storage"`
	Canon         string `json:"canon"`
	RNG           string `json:"rng"`
}

// Matches requires a complete, exact pin even on recovery.
func (v Versions) Matches(pinned Versions) bool {
	return v == pinned && wire.ValidID(v.Game) && v.GameBuild != "" && v.ProviderBuild != "" &&
		v.Data != "" && v.Index != "" && v.Ledger != "" && v.Config != "" &&
		v.Storage != "" && v.Canon == CanonVersion && v.RNG == RNGVersion
}

// ValidRefs checks the syntax of a citation list. Rule catalog resolution
// belongs to the pinned rules implementation.
func ValidRefs(refs wire.Refs) bool {
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if seen[ref] || !wire.ValidRef(ref) {
			return false
		}
		seen[ref] = true
	}
	return len(refs) > 0
}
