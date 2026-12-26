// Package wire defines the closed client protocol and canon-v1 codec.
package wire

const (
	Version         = 1
	MaxRequestBytes = 1 << 20
	MaxInt          = 1<<53 - 1
)

type (
	ID     = string
	Int    = int64
	Nat    = int64
	Pos    = int64
	Refs   = []string
	Scalar = any // string, bool or Int
	Fields = map[ID]Scalar
	Path   = []Step
	Join   = string
	Tag    = string
	Reason = string
	Source = string
	Level  = string
)

// Request is a tagged union. DecodeRequest validates the field set and expands
// defaults before use. In particular, nil After on wait means no lower bound.
type Request struct {
	V         int     `json:"v"`
	Cmd       string  `json:"cmd"`
	Match     ID      `json:"match,omitempty"`
	Seat      ID      `json:"seat,omitempty"`
	CommandID string  `json:"commandId,omitempty"`
	Basis     string  `json:"basis,omitempty"`
	Game      ID      `json:"game,omitempty"`
	Config    *Config `json:"config,omitempty"`
	Path      Path    `json:"path,omitzero"`
	Cursor    *string `json:"cursor,omitempty"`
	Action    *Action `json:"action,omitempty"`
	To        *Nat    `json:"to,omitempty"`
	After     *Nat    `json:"after,omitempty"`
	Limit     Pos     `json:"limit,omitempty"`
	Timeout   Pos     `json:"timeout,omitempty"`
	Ref       string  `json:"ref,omitempty"`
	Grep      *string `json:"grep,omitempty"`
	Regex     bool    `json:"regex,omitempty"`
	EventID   Pos     `json:"eventId,omitempty"`
	Op        string  `json:"op,omitempty"`
	Input     string  `json:"input,omitempty"`
	Policy    *Policy `json:"policy,omitempty"`
	Channel   ID      `json:"channel,omitempty"`
	Window    ID      `json:"window,omitempty"`
	Text      string  `json:"text,omitempty"`
}

func (r Request) IsWrite() bool {
	switch r.Cmd {
	case "new", "commit", "draft", "undo":
		return true
	case "table":
		return r.Op == "activity" || r.Op == "configure" || r.Op == "revoke" || r.Op == "send"
	}
	return false
}

type Config struct {
	Scenario ID     `json:"scenario"`
	Seats    []ID   `json:"seats"`
	Variants Fields `json:"variants"`
}
type Step struct {
	Name   ID   `json:"name"`
	IDs    []ID `json:"ids,omitzero"`
	Number *Int `json:"number,omitempty"`
}
type Action struct {
	Kind ID   `json:"kind"`
	Path Path `json:"path"`
}
type Slot struct {
	Name    ID   `json:"name"`
	Kind    ID   `json:"kind"`
	RuleRef Refs `json:"ruleRef"`
	Min     *Int `json:"min,omitempty"`
	Max     *Int `json:"max,omitempty"`
	Step    *Pos `json:"step,omitempty"`
}
type Option struct {
	ID    ID     `json:"id"`
	Label string `json:"label"`
	Path  Path   `json:"path"`
	Leaf  bool   `json:"leaf"`
}
type ActionNode struct {
	Slot         Slot     `json:"slot"`
	Options      []Option `json:"options"`
	Total        *Nat     `json:"total"`
	Cursor       *string  `json:"cursor"`
	Completeness ID       `json:"completeness"`
}

type View struct {
	Entities []Entity `json:"entities"`
	Zones    []Zone   `json:"zones"`
	Tracks   []Track  `json:"tracks"`
	Prompts  []Prompt `json:"prompts"`
	Panels   []Panel  `json:"panels"`
}
type Entity struct {
	ID     ID     `json:"id"`
	Kind   ID     `json:"kind"`
	At     ID     `json:"at"`
	Owner  *ID    `json:"owner"`
	Facets Fields `json:"facets"`
}
type Zone struct {
	ID    ID  `json:"id"`
	Kind  ID  `json:"kind"`
	Owner *ID `json:"owner"`
}
type Track struct {
	ID    ID  `json:"id"`
	Value Int `json:"value"`
	Min   Int `json:"min"`
	Max   Int `json:"max"`
}
type Panel struct {
	ID     ID     `json:"id"`
	Widget ID     `json:"widget"`
	Props  Fields `json:"props"`
}
type Prompt struct {
	ID      ID    `json:"id"`
	Ver     Pos   `json:"ver"`
	Seat    ID    `json:"seat"`
	Join    Join  `json:"join"`
	Tags    []Tag `json:"tags"`
	RuleRef Refs  `json:"ruleRef"`
}
type Control struct {
	Kind  ID     `json:"kind"`
	Basis string `json:"basis"`
}
type VisibleEvent struct {
	Kind    ID     `json:"kind"`
	Source  Source `json:"source"`
	RuleRef Refs   `json:"ruleRef"`
	Fields  Fields `json:"fields"`
}
type StreamEvent struct {
	EventID Pos          `json:"eventId"`
	Rev     Pos          `json:"rev"`
	Event   VisibleEvent `json:"event"`
}
type Stop struct {
	Reason  Reason `json:"reason"`
	RuleRef Refs   `json:"ruleRef"`
}
type Now struct {
	Yours     []ID `json:"yours"`
	WaitingOn []ID `json:"waitingOn"`
	Where     []ID `json:"where"`
}
type Links struct {
	Rule string `json:"rule,omitempty"`
	View string `json:"view,omitempty"`
}
type Reject struct {
	Code    ID       `json:"code"`
	RuleRef Refs     `json:"ruleRef"`
	Slot    *ID      `json:"slot"`
	Message string   `json:"message"`
	Fix     []string `json:"fix"`
}
type CommitReceipt struct {
	CommandID string `json:"commandId"`
	Rev       Pos    `json:"rev"`
	Events    [2]Pos `json:"events"`
	ViewHash  string `json:"viewHash"`
}

type Response struct {
	V        int            `json:"v"`
	OK       bool           `json:"ok"`
	Rev      Nat            `json:"rev"`
	Now      Now            `json:"now"`
	Next     []string       `json:"next"`
	Links    Links          `json:"links"`
	Data     Data           `json:"data,omitempty"`
	Receipt  *CommitReceipt `json:"receipt,omitempty"`
	Reject   *Reject        `json:"reject,omitempty"`
	Replayed bool           `json:"replayed,omitempty"`
}

// Data limits success envelopes to the projected result types below.
type Data interface{ wireData() }

type ViewData struct {
	View     View      `json:"view"`
	Controls []Control `json:"controls"`
	Privacy  string    `json:"privacy"`
}
type ExpandData struct {
	Node ActionNode `json:"node"`
}
type PreviewData struct {
	Events       []VisibleEvent `json:"events"`
	Stop         *Stop          `json:"stop"`
	Irreversible bool           `json:"irreversible"`
}
type WriteData struct {
	View   View          `json:"view"`
	Events []StreamEvent `json:"events"`
}
type LogData struct {
	Events []StreamEvent `json:"events"`
	After  Nat           `json:"after"`
}
type WaitData struct {
	TimedOut bool `json:"timedOut"`
	View     View `json:"view"`
}
type DoctorData struct {
	Version string  `json:"version"`
	Checks  []Check `json:"checks"`
}
type Check struct {
	ID   ID   `json:"id"`
	OK   bool `json:"ok"`
	Code ID   `json:"code"`
}

func (ViewData) wireData()    {}
func (ExpandData) wireData()  {}
func (PreviewData) wireData() {}
func (WriteData) wireData()   {}
func (LogData) wireData()     {}
func (WaitData) wireData()    {}
func (DoctorData) wireData()  {}
