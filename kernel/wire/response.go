package wire

import (
	"reflect"
	"strings"
)

// DecodeResponse returns Data as a concrete value (not a pointer).
func DecodeResponse(packet []byte) (Response, error) {
	raw, err := parse(packet)
	m, ok := raw.(object)
	if err != nil || !ok {
		return Response{}, invalid
	}
	var r Response
	if _, exists := m["replayed"]; exists && m["replayed"] != true {
		return Response{}, invalid
	}
	if !bind(reflect.ValueOf(&r).Elem(), m) || !r.validEnvelope() {
		return Response{}, invalid
	}
	return r, nil
}

func resultType[T Data]() reflect.Type { return reflect.TypeFor[T]() }

// More specific variants precede shared keys (view, events, policy, etc.).
// The selected DTO must still match the entire closed object.
func result(m object) Data {
	for _, variant := range [...]struct {
		key string
		typ reflect.Type
	}{
		{"controls", resultType[ViewData]()},
		{"node", resultType[ExpandData]()},
		{"irreversible", resultType[PreviewData]()},
		{"timedOut", resultType[WaitData]()},
		{"view", resultType[WriteData]()},
		{"events", resultType[LogData]()},
		{"entry", resultType[RuleData]()},
		{"hits", resultType[GrepData]()},
		{"chain", resultType[WhyData]()},
		{"checks", resultType[DoctorData]()},
		{"channels", resultType[StatusData]()},
		{"leaseMs", resultType[ActivityData]()},
		{"policy", resultType[ConfigureData]()},
		{"delegated", resultType[RevokeData]()},
		{"messageId", resultType[SendData]()},
		{"messages", resultType[InboxData]()},
	} {
		if m[variant.key] != nil {
			dst := reflect.New(variant.typ).Elem()
			if !bind(dst, m) {
				return nil
			}
			return dst.Interface().(Data)
		}
	}
	return nil
}

func (r Response) validEnvelope() bool {
	if r.V != Version || r.Rev < 0 || !ids(r.Now.Yours) || !ids(r.Now.WaitingOn) || !every(r.Now.Where, ValidID) {
		return false
	}
	if !r.OK {
		e := r.Reject
		return r.Receipt == nil && r.Data == nil && e != nil && ValidID(e.Code) &&
			(e.Slot == nil || ValidID(*e.Slot)) && validRefs(e.RuleRef)
	}
	if r.Reject != nil || r.Data == nil {
		return false
	}
	v := reflect.Indirect(reflect.ValueOf(r.Data))
	if !v.IsValid() {
		return false
	}
	data := v.Interface()
	if r.Receipt != nil {
		var view View
		switch d := data.(type) {
		case ViewData:
			view = d.View
		case WriteData:
			view = d.View
		default:
			return false
		}
		c := r.Receipt
		h, err := Digest(view)
		if err != nil || h != c.ViewHash || !ValidCommandID(c.CommandID) || c.Rev != r.Rev || c.Rev < 1 ||
			c.Events[0] < 1 || c.Events[1] < c.Events[0] {
			return false
		}
	}
	switch d := data.(type) {
	case WriteData:
		return r.Receipt != nil && viewOK(d.View) && writtenEvents(d.Events, *r.Receipt)
	case ViewData:
		controlOK := func(c Control) bool {
			return (c.Kind == "undo" || c.Kind == "amend") && ValidBasis(c.Basis) && strings.HasPrefix(c.Basis, "ctl."+c.Kind+"@")
		}
		return (!r.Replayed || r.Receipt != nil) && (d.Privacy == "certified" || d.Privacy == "uncertified") &&
			viewOK(d.View) && every(d.Controls, controlOK)
	case ActivityData:
		return d.LeaseMs >= 0 && ValidCommandID(d.Ack.CommandID)
	case ConfigureData:
		return ValidCommandID(d.Ack.CommandID) && policyOK(d.Policy)
	case RevokeData:
		return !d.Delegated && ValidCommandID(d.Ack.CommandID)
	case SendData:
		return d.MessageID > 0 && ValidCommandID(d.Ack.CommandID)
	}
	if r.Replayed {
		return false
	}
	switch d := data.(type) {
	case StatusData:
		return d.LeaseMs >= 0 && policyOK(d.Policy) && named(d.Channels, func(c Channel) (ID, bool) {
			return c.ID, ValidID(c.Kind) && ValidID(c.Window) && ids(c.Members) && (c.Remaining == nil || *c.Remaining >= 0)
		})
	case LogData:
		return page(d.Events, d.After, 200, func(e StreamEvent) (Pos, bool) {
			return e.EventID, e.Rev > 0 && eventOK(e.Event)
		})
	case InboxData:
		return page(d.Messages, d.After, 50, func(m Message) (Pos, bool) {
			return m.MessageID, ValidID(m.Seat) && ValidID(m.Window) && messageText(m.Text)
		})
	case GrepData:
		return len(d.Hits) <= 10 && every(d.Hits, func(h Hit) bool { return ValidRef(h.Ref) })
	case ExpandData:
		return nodeOK(d.Node)
	case PreviewData:
		s := d.Stop
		return every(d.Events, eventOK) && (s == nil || d.Irreversible && validRefs(s.RuleRef) &&
			(s.Reason == "random" || s.Reason == "hidden" || s.Reason == "other-seat"))
	case WaitData:
		return viewOK(d.View)
	case RuleData:
		return entryOK(d.Entry) && every(d.Errata, entryOK) && every(d.FAQ, entryOK) && every(d.Rulings, rulingOK) &&
			(len(d.Effective) == 0 || validRefs(d.Effective))
	case WhyData:
		return validRefs(d.RuleRef) && every(d.Rulings, rulingOK) && every(d.Chain, func(s ChainStep) bool {
			return validRefs(s.RuleRef) && ValidID(s.Operation)
		})
	case DoctorData:
		return every(d.Checks, func(c Check) bool { return ValidID(c.ID) && ValidID(c.Code) })
	default:
		return false
	}
}

func validRefs(a Refs) bool {
	return len(a) > 0 && every(a, ValidRef) && distinct(a)
}

func refGame(game string) bool {
	return token(game, "-") && (game[0] >= 'a' && game[0] <= 'z' || game[0] >= 'A' && game[0] <= 'Z')
}

func ValidRef(s string) bool {
	game, rest, _ := strings.Cut(s, ":")
	source, loc, _ := strings.Cut(rest, "#")
	name, edition, hasEdition := strings.Cut(source, "@")
	return refGame(game) && token(name, ".-") && (!hasEdition || token(edition, ".-")) && token(loc, ".-")
}
