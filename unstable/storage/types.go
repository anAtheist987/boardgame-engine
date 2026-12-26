// Package storage owns the authority's private per-match rules journal.
package storage

import (
	"encoding/json"
	"errors"

	"bge.invalid/engine/kernel/wire"
)

const (
	StorageVersion = "storage-v1"
	CanonVersion   = "canon-v1"
	RNGVersion     = "rng-v1"
)

var (
	ErrLocked    = errors.New("match locked")
	ErrStore     = errors.New("STORE_FAULT")
	ErrUnknown   = errors.New("OUTCOME_UNKNOWN")
	ErrPinned    = errors.New("RULES_PINNED")
	ErrIDReuse   = errors.New("ID_REUSE")
	ErrDuplicate = errors.New("already recorded")
	ErrInvalid   = errors.New("invalid journal input")
)

type Pins struct {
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

type Genesis struct {
	Pins Pins     `json:"pins"`
	Seed [32]byte `json:"seed"`
}

// Step belongs only to a successful transaction. K supplies ordered Facts,
// the three opaque JSON values and the visible batches at emission time.
type Step struct {
	Seq         int64                          `json:"seq"`
	UndoFloor   int64                          `json:"undoFloor"`
	StateHash   string                         `json:"stateHash"`
	Facts       json.RawMessage                `json:"facts"`
	Random      json.RawMessage                `json:"random"`
	Issued      json.RawMessage                `json:"issued"`
	Projections json.RawMessage                `json:"projections"`
	Batches     map[string][]wire.VisibleEvent `json:"batches"`
}

type Record struct {
	Request wire.Request
	Result  wire.Response
	Genesis *Genesis
	Step    *Step
}

// Row indexes one visible transaction. Events is cumulative through this row.
type Row struct {
	Offset int64
	Seq    int64
	Events int64
}

// Recovery runs under the OS lock. CheckPins also runs on new creation.
// Replay receives successes only and resets on creation. Restore is optional.
type Recovery struct {
	CheckPins func(Pins) error
	Restore   func(create, at Record, payload []byte) error
	Replay    func(Record) error
}
