package replay

import (
	"reflect"
	"slices"
	"strconv"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

// A cached retry confirms an older result. It must never rewind the current
// projection or count as another successful write.
type exchange struct {
	request, response string
}

type transcript struct {
	header
	writes                       map[string]exchange
	rev, lastEvent, lastWriteRev int64
	view                         *wire.View
	promptIDs                    map[string]bool
	viewed, written, terminal    bool
	events                       map[int64]wire.StreamEvent
	controls                     map[string]bool
	preview                      map[string]*wire.Action
}

func (t *transcript) accept(q wire.Request, r wire.Response) bool {
	switch q.Cmd {
	case "new":
		if q.Game != t.game || !publicFields(q.Config.Variants) {
			return false
		}
	case "view", "expand", "preview", "commit", "draft", "undo", "wait", "log":
	default:
		return false
	}
	if t.rev == 0 && (q.Cmd != "new" || !r.OK) || !publicReply(q, r) {
		return false
	}
	if q.IsWrite() {
		if !t.checkID(q, r) {
			return false
		}
		if r.Replayed {
			return true
		}
	}
	if !r.OK && r.Rev == 0 {
		return len(r.Now.Where)+len(r.Now.WaitingOn)+len(r.Now.Yours) == 0
	}
	if r.Receipt != nil && !t.advanceWrite(q, *r.Receipt) {
		return false
	}
	end := slices.Equal(r.Now.Where, []string{"terminal"})
	if end && len(r.Now.Yours)+len(r.Now.WaitingOn) != 0 || slices.Contains(r.Now.Where, "terminal") != end {
		return false
	}
	if r.Rev < t.rev || r.Rev == t.rev && end != t.terminal {
		return false
	}
	if r.Rev != t.rev {
		t.view, t.controls = nil, nil
		t.preview = make(map[string]*wire.Action)
		t.rev, t.terminal = r.Rev, end
	}
	if r.OK && !t.checkData(q, r) {
		return false
	}
	if t.view != nil {
		for _, id := range r.Now.Yours {
			if !t.promptIDs[id] {
				return false
			}
		}
	}
	return true
}

// Only durable writes and game rejections reserve a command ID (DESIGN 6.1).
func (t *transcript) checkID(q wire.Request, r wire.Response) bool {
	req, err := wire.Digest(q)
	if err != nil {
		return false
	}
	old, found := t.writes[q.CommandID]
	if !r.OK && r.Reject.Code == "ID_REUSE" {
		return !r.Replayed && found && old.request != req
	}
	if !r.OK {
		switch r.Reject.Code {
		case "LEASE_HELD", "ORDER_BLOCKED", "CONFIRM_REQUIRED", "EXISTS":
			return !r.Replayed
		}
		if r.ExitCode() != wire.ExitRejected {
			return !r.Replayed
		}
	}
	retry := r.Replayed
	r.Replayed = false
	res, err := wire.Digest(r)
	if err != nil {
		return false
	}
	current := exchange{req, res}
	if retry {
		return found && old == current
	}
	if found {
		return false
	}
	t.writes[q.CommandID] = current
	return true
}

func (t *transcript) advanceWrite(q wire.Request, c wire.CommitReceipt) bool {
	// Intervening visible transactions by other seats each contribute at least one event.
	gap := c.Rev - t.lastWriteRev
	if c.Rev <= t.rev || c.Events[0] < t.lastEvent+gap || gap == 1 && c.Events[0] != t.lastEvent+1 {
		return false
	}
	if q.Cmd == "new" {
		if t.rev != 0 {
			return false
		}
	} else {
		if !matchesPreview(q, t.preview[q.Basis]) {
			return false
		}
		t.written = true
	}
	t.lastWriteRev, t.lastEvent = c.Rev, c.Events[1]
	return true
}

func (t *transcript) checkData(q wire.Request, r wire.Response) bool {
	switch d := r.Data.(type) {
	case wire.ViewData:
		if q.Cmd == "view" {
			t.viewed = true
		}
		t.controls = make(map[string]bool)
		for _, c := range d.Controls {
			t.controls[c.Basis] = true
			if c.Basis != "ctl."+c.Kind+"@"+strconv.FormatInt(t.rev, 10) {
				return false
			}
		}
		return d.Privacy == t.privacy && t.observe(d.View)
	case wire.WriteData:
		return t.checkEvents(d.Events) && t.observe(d.View)
	case wire.WaitData:
		return (q.After == nil || *q.After <= r.Rev) && t.observe(d.View)
	case wire.LogData:
		if t.rev == t.lastWriteRev && d.After > t.lastEvent {
			return false
		}
		if int64(len(d.Events)) > q.Limit || d.After != *q.After+int64(len(d.Events)) {
			return false
		}
		for i, e := range d.Events {
			if e.EventID != *q.After+int64(i)+1 || e.Rev > r.Rev {
				return false
			}
		}
		return t.checkEvents(d.Events)
	case wire.ExpandData:
		if !t.viewed || !t.knownBasis(q.Basis) {
			return false
		}
		if _, ok := t.preview[q.Basis]; !ok {
			t.preview[q.Basis] = nil
		}
		return true
	case wire.PreviewData:
		if _, expanded := t.preview[q.Basis]; !expanded {
			return false
		}
		t.preview[q.Basis] = q.Action
		return true
	}
	return false
}

func (t *transcript) checkEvents(events []wire.StreamEvent) bool {
	for _, e := range events {
		if old, found := t.events[e.EventID]; found && !reflect.DeepEqual(old, e) {
			return false
		}
		t.events[e.EventID] = e
	}
	return true
}

func matchesPreview(q wire.Request, a *wire.Action) bool {
	if a == nil {
		return false
	}
	if q.Cmd == "undo" {
		// DecodeRequest already validated the two-step undo preview.
		return a.Kind == "undo" && *a.Path[1].Number == *q.To
	}
	return reflect.DeepEqual(q.Action, a)
}

func (t *transcript) knownBasis(basis string) bool {
	if strings.HasPrefix(basis, "ctl.") {
		return t.controls[basis]
	}
	if t.view != nil {
		for _, p := range t.view.Prompts {
			if basis == p.ID+"@"+strconv.FormatInt(p.Ver, 10) {
				return true
			}
		}
	}
	return false
}

func (t *transcript) observe(v wire.View) bool {
	if t.view != nil && !reflect.DeepEqual(*t.view, v) || t.terminal && len(v.Prompts) != 0 {
		return false
	}
	for _, e := range v.Entities {
		if !publicFields(e.Facets) {
			return false
		}
	}
	for _, p := range v.Panels {
		if !publicFields(p.Props) {
			return false
		}
	}
	ids := make(map[string]bool, len(v.Prompts))
	for _, p := range v.Prompts {
		if p.Seat != t.seat {
			return false
		}
		ids[p.ID] = true
	}
	t.promptIDs = ids
	t.view = &v
	return true
}
