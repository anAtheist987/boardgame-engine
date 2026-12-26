package wire

import (
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

func put(m object, key string, val any) {
	if _, ok := m[key]; !ok {
		m[key] = val
	}
}

// The same defaults apply to input packets and typed requests in a digest.
func defaults(m object) {
	switch m["cmd"] {
	case "expand":
		put(m, "path", []any{})
		put(m, "cursor", nil)
	case "log":
		put(m, "after", int64(0))
		put(m, "limit", int64(50))
	case "rule":
		if _, grep := m["grep"]; grep {
			put(m, "regex", false)
		}
	case "table":
		if m["op"] == "configure" {
			switch p := m["policy"].(type) {
			case object:
				put(p, "level", "L2")
				put(p, "enabled", false)
				put(p, "overrides", object{})
				put(p, "orders", []any{})
			case *Policy:
				if p != nil && p.Level == "" {
					copy := *p
					copy.Level = "L2"
					m["policy"] = copy
				}
			}
		}
	}
}

// DecodeRequest validates shape only. Position-dependent checks (such as
// authorization, cursor bindings, catalogs and legal prefixes) are downstream.
func DecodeRequest(packet []byte) (Request, error) {
	if len(packet) > MaxRequestBytes {
		return Request{}, invalid
	}
	raw, err := parse(packet)
	m, ok := raw.(object)
	if err != nil || !ok {
		return Request{}, invalid
	}
	defaults(m)
	var r Request
	if !bind(reflect.ValueOf(&r).Elem(), m) || r.V != Version {
		return Request{}, invalid
	}
	if r.IsWrite() {
		if _, ok := m["commandId"]; !ok {
			return Request{}, missingID
		}
		if !ValidCommandID(r.CommandID) {
			return Request{}, invalid
		}
	}
	if !r.valid(m) {
		return Request{}, invalid
	}
	return r, nil
}

// No keys outside the selected variant, even ones supplied as zero values.
func (r Request) valid(m object) bool {
	exact := func(names string) bool {
		keys := strings.Fields(names)
		if len(m) != 2+len(keys) {
			return false
		}
		for _, k := range keys {
			if _, ok := m[k]; !ok {
				return false
			}
		}
		return true
	}
	switch r.Cmd {
	case "doctor":
		return exact("") || exact("game") && ValidID(r.Game)
	case "rule":
		return ValidID(r.Game) && (exact("game ref") && r.Ref != "" || exact("game grep regex"))
	}
	if !ValidID(r.Match) || !ValidID(r.Seat) {
		return false
	}
	const seat = "match seat "
	const basis = seat + "basis "
	if _, ok := m["basis"]; ok && !ValidBasis(r.Basis) {
		return false
	}
	if r.After != nil && *r.After < 0 {
		return false
	}
	switch r.Cmd {
	case "new":
		return exact(seat+"commandId game config") && ValidID(r.Game) && ValidID(r.Config.Scenario) &&
			ids(r.Config.Seats) && slices.Contains(r.Config.Seats, r.Seat)
	case "view":
		return exact(seat)
	case "expand":
		return exact(basis+"path cursor") && pathOK(r.Path)
	case "preview":
		return exact(basis+"action") && actionOK(r.Cmd, *r.Action)
	case "commit", "draft":
		return exact(basis+"commandId action") && actionOK(r.Cmd, *r.Action)
	case "undo":
		return exact(basis+"commandId to") && *r.To >= 0
	case "log":
		return exact(seat+"after limit") && r.Limit > 0 && r.Limit <= 200
	case "wait":
		return (exact(seat+"timeout") || exact(seat+"timeout after")) && r.Timeout > 0 && r.Timeout <= 60000
	case "why":
		return exact(seat+"eventId") && r.EventID > 0 || exact(seat+"ref") && r.Ref != ""
	case "table":
		const op = seat + "op "
		const write = op + "commandId "
		switch r.Op {
		case "status":
			return exact(op)
		case "activity":
			return exact(write+"input") && (r.Input == "touch" || r.Input == "key" || r.Input == "speech")
		case "configure":
			return exact(write+"policy") && policyOK(*r.Policy)
		case "revoke":
			return exact(write)
		case "send":
			return exact(write+"channel window text") && ValidID(r.Channel) && ValidID(r.Window) && messageText(r.Text)
		case "inbox":
			return exact(op+"channel after") && ValidID(r.Channel)
		}
	}
	return false
}

func messageText(s string) bool { return s != "" && utf8.RuneCountInString(s) <= 1000 }
