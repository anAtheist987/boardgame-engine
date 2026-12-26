// Package proto defines the private, bidirectional Provider v1 protocol.
package proto

import (
	"encoding/json"

	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

type Empty struct{}
type Info struct {
	Version      int           `json:"version"`
	Versions     game.Versions `json:"versions"`
	Privacy      string        `json:"privacy"`
	Capabilities []string      `json:"capabilities"`
}

func (i Info) Valid() bool {
	v := i.Versions
	if v.Config != "" {
		return false
	}
	v.Config = "per-match"
	return i.Version == 1 && v.Matches(v) && (i.Privacy == "certified" || i.Privacy == "uncertified") && len(i.Capabilities) == 0
}

type Reject struct {
	Code    string    `json:"code"`
	Slot    string    `json:"slot,omitempty"`
	RuleRef wire.Refs `json:"ruleRef"`
}

type Setup struct {
	Config wire.Config `json:"config"`
}
type ForSeat struct {
	State json.RawMessage `json:"state"`
	Seat  string          `json:"seat"`
}
type Expand struct {
	State  json.RawMessage `json:"state"`
	Seat   string          `json:"seat"`
	Key    string          `json:"key"`
	Basis  string          `json:"basis"`
	Path   wire.Path       `json:"path"`
	Cursor *string         `json:"cursor"`
}
type Apply struct {
	Seat   string      `json:"seat"`
	Key    string      `json:"key"`
	Action wire.Action `json:"action"`
}
type Reduce struct {
	State json.RawMessage `json:"state"`
	Fact  game.Fact       `json:"fact"`
}
type Redact struct {
	Fact game.Fact `json:"fact"`
	Seat string    `json:"seat"`
}
type Allow struct {
	Namespace string      `json:"namespace"`
	Kind      string      `json:"kind"`
	Fields    wire.Fields `json:"fields"`
}
type State struct {
	State json.RawMessage `json:"state"`
}
type Decisions struct {
	Decisions []game.Decision `json:"decisions"`
}
type Event struct {
	Event *wire.VisibleEvent `json:"event"`
}
type Allowed struct {
	Allowed bool `json:"allowed"`
}
type Emit struct {
	Fact game.Fact `json:"fact"`
}
type Draw struct {
	Bound   wire.Pos  `json:"bound"`
	RuleRef wire.Refs `json:"ruleRef"`
}
type Drawn struct {
	Value wire.Nat `json:"value"`
}
type Join struct {
	Pass bool `json:"pass"`
}

// Message is the closed union of requests, callbacks and their replies.
// Ret and Args are decoded against the outstanding operation's schema.
type Message struct {
	ID      int64           `json:"id,omitempty"`
	CB      int64           `json:"cb,omitempty"`
	Parent  int64           `json:"parent,omitempty"`
	Op      string          `json:"op,omitempty"`
	Call    string          `json:"call,omitempty"`
	Args    json.RawMessage `json:"args,omitzero"`
	OK      *bool           `json:"ok,omitempty"`
	Ret     json.RawMessage `json:"ret,omitzero"`
	Reject  *Reject         `json:"reject,omitempty"`
	Fault   string          `json:"fault,omitempty"`
	Stop    bool            `json:"stop,omitempty"`
	Stopped bool            `json:"stopped,omitempty"`
}

func (m Message) valid() bool {
	if m.Parent < 0 || (m.Parent > 0) != (m.Call != "") {
		return false
	}
	if (m.ID > 0) == (m.CB > 0) || m.ID < 0 || m.CB < 0 {
		return false
	}
	if m.OK == nil {
		return (m.Op != "" && m.ID > 0 && m.Call == "" || m.Call != "" && m.CB > 0 && m.Op == "") &&
			object(m.Args) && m.Ret == nil && m.Reject == nil && m.Fault == "" && !m.Stop && !m.Stopped
	}
	if m.Args != nil || m.Op != "" || m.Call != "" {
		return false
	}
	if *m.OK {
		return object(m.Ret) && m.Reject == nil && m.Fault == "" && !m.Stop && !m.Stopped
	}
	if m.Ret != nil {
		return false
	}
	if m.CB > 0 {
		return m.Stop && m.Reject == nil && m.Fault == "" && !m.Stopped
	}
	if m.Stop {
		return false
	}
	if m.Reject != nil {
		r := m.Reject
		return m.Fault == "" && !m.Stopped && wire.ValidID(r.Code) && wire.ExitCode(r.Code) == wire.ExitRejected &&
			(r.Slot == "" || wire.ValidID(r.Slot)) && game.ValidRefs(r.RuleRef)
	}
	return m.Stopped != (m.Fault != "")
}
func object(raw json.RawMessage) bool { return len(raw) > 0 && raw[0] == '{' }
func Bool(b bool) *bool               { return &b }
