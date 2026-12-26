// Package trace freezes plans and writes private per-input observations.
package trace

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Trace is H's latest complete commit, including on a silent input.
// Keep fields in canon-v1 order for headDigest. All strings are restricted
// to safe ASCII and encoding/json sorts the seat map keys.
type Trace struct {
	DecisionsDigest string            `json:"decisionsDigest"`
	EventDigests    map[string]string `json:"eventDigests"`
	RNGCounter      int64             `json:"rngCounter"`
	RNGTraceDigest  string            `json:"rngTraceDigest"`
	Seq             int64             `json:"seq"`
	StateHash       string            `json:"stateHash"`
	ViewHashes      map[string]string `json:"viewHashes"`
}

func (t Trace) hash() string {
	b, _ := json.Marshal(t)
	return digest(b)
}

func seatMap(m map[string]string, seats []string) bool {
	if len(m) != len(seats) {
		return false
	}
	for _, s := range seats {
		if !digestID.MatchString(m[s]) {
			return false
		}
	}
	return true
}

// DecodeTrace accepts one LF-terminated successful tagged trace reply.
func DecodeTrace(stdout []byte, seats []string) (Trace, error) {
	var reply struct {
		V    int   `json:"v"`
		OK   bool  `json:"ok"`
		Data Trace `json:"data"`
	}
	if !roster(seats) || len(stdout) == 0 || stdout[len(stdout)-1] != '\n' ||
		bytes.ContainsAny(stdout[:len(stdout)-1], "\r\n") ||
		!closed(stdout, &reply) || reply.V != 1 || !reply.OK {
		return Trace{}, errors.New("trace")
	}
	t := reply.Data
	if t.Seq < 1 || !digests(t.StateHash, t.DecisionsDigest, t.RNGTraceDigest) ||
		!seatMap(t.ViewHashes, seats) || !seatMap(t.EventDigests, seats) {
		return Trace{}, errors.New("trace")
	}
	return t, nil
}
