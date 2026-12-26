package pilot

import (
	"crypto/rand"
	"slices"
	"time"
)

// Attempt is the restricted §11.2 row. Unmeasured fields remain null.
// The pilot has no language model, private view export or speech input.
type Attempt struct {
	TraceID           string    `json:"traceId"`
	TS                time.Time `json:"ts"`
	Match             string    `json:"match"`
	Seat              string    `json:"seat"`
	Rev               int64     `json:"rev"`
	PromptID          *string   `json:"promptId"`
	Basis             *string   `json:"basis"`
	CommandID         *string   `json:"commandId"`
	Tags              []string  `json:"tags"`
	OptionsCount      *int64    `json:"optionsCount"`
	Route             string    `json:"route"`
	Tier              string    `json:"tier"`
	Model             *string   `json:"model"`
	LatencyMS         Latency   `json:"latencyMs"`
	HumanWaitMS       *int64    `json:"humanWaitMs"`
	Chosen            []string  `json:"chosen"`
	Margin            *float64  `json:"margin"`
	EscalatedFrom     *string   `json:"escalatedFrom"`
	Rejected          *string   `json:"rejected"`
	OverriddenByHuman bool      `json:"overriddenByHuman"`
	FrustrationTag    *string   `json:"frustrationTag"`
	SnapshotRef       *string   `json:"snapshotRef"`
	Cost              *Cost     `json:"cost"`
	ConnReused        *bool     `json:"connReused"`
	Outcome           string    `json:"outcome"`
}

type Cost struct {
	AmountMicros int64  `json:"amountMicros"`
	Currency     string `json:"currency"`
	Estimated    bool   `json:"estimated"`
}

type Latency struct {
	Queue *int64 `json:"queue"`
	TTFB  *int64 `json:"ttfb"`
	Total int64  `json:"total"`
}

// Keep the packet and other working state outside the callback's type.
type attempt struct {
	TraceID, PromptID, Basis, CommandID string
	TS                                  time.Time
	Rev                                 int64
	Tags, Chosen                        []string
	OptionsCount                        *int64
	Retry                               bool
	packet                              []byte
}

func (s seat) start() attempt {
	return attempt{TraceID: rand.Text(), TS: time.Now()}
}

func optional(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func (s seat) emit(a attempt, w Wake) {
	if s.Telemetry == nil {
		return
	}
	row := Attempt{
		TraceID: a.TraceID, TS: a.TS.UTC(), Match: s.Match, Seat: s.Seat, Rev: a.Rev,
		PromptID: optional(a.PromptID), Basis: optional(a.Basis), CommandID: optional(a.CommandID),
		Tags: append([]string{}, a.Tags...), Chosen: append([]string{}, a.Chosen...),
		Route: "pilot", Tier: "T0", Outcome: w.Reason, Rejected: optional(w.Code),
		LatencyMS: Latency{Total: time.Since(a.TS).Milliseconds()},
	}
	if a.OptionsCount != nil {
		total := *a.OptionsCount
		row.OptionsCount = &total
	}
	if a.Retry {
		row.FrustrationTag = optional("retry")
	}
	if slices.Contains([]string{"decision", "multiple", "incomplete", "mechanical", "choice", "boundary", "policy"}, w.Reason) {
		row.EscalatedFrom = optional("T0")
	}
	s.Telemetry(row)
}
