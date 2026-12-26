package wire

import (
	"reflect"
	"strings"
	"testing"
)

func TestBindRejectsUnsupportedKinds(t *testing.T) {
	// The JSON reader emits int64. Even a matching Go type cannot opt a
	// destination outside the DTO vocabulary into binding.
	for _, src := range []any{
		int8(1), int16(1), int32(1), uint(1), uint8(1), uint16(1), uint32(1), uint64(1),
		uintptr(0), float32(0), float64(0), complex64(0), complex128(0), (func())(nil), (chan int)(nil),
	} {
		dst := reflect.New(reflect.TypeOf(src)).Elem()
		if bind(dst, src) {
			t.Errorf("bound unsupported kind %s", dst.Kind())
		}
	}
	if bind(reflect.Value{}, nil) || bind(reflect.ValueOf(new(map[int]string)).Elem(), object{"a": "b"}) {
		t.Error("bound invalid destination or non-string map key")
	}
}

func TestCanonicalUnsupportedKinds(t *testing.T) {
	for _, v := range []any{
		uintptr(0), float32(1), float64(1), complex64(0), complex128(0), (func())(nil), (chan int)(nil),
		struct {
			F float64 `json:"f,omitempty"`
		}{},
		struct {
			F func() `json:"f,omitzero"`
		}{},
	} {
		if b, err := Canonical(v); err == nil || b != nil {
			t.Errorf("encoded unsupported %T", v)
		}
	}
}

func TestCanonicalNamedStringKeys(t *testing.T) {
	type key string
	m := map[key]any{"😀": nil, "\ue000": true, "é": 2, "e\u0301": 1, "Z": false}
	const want = "{\"Z\":false,\"e\u0301\":1,\"é\":2,\"\ue000\":true,\"😀\":null}"
	for range 10 {
		if b, err := Canonical(m); err != nil || string(b) != want {
			t.Fatal("named map keys changed UTF-8 byte order")
		}
	}
}

func TestReceiptRangeBinding(t *testing.T) {
	for _, input := range []any{
		[]any{int64(1)}, []any{int64(1), int64(2), int64(3)},
		[]any{nil, int64(1)}, []any{int64(1), "2"},
	} {
		var events [2]Pos
		if bind(reflect.ValueOf(&events).Elem(), input) {
			t.Error("accepted malformed receipt range")
		}
	}
}

func TestResultBinding(t *testing.T) {
	const base = `{"v":1,"ok":true,"rev":0,"now":{"yours":[],"waitingOn":[],"where":[]},"next":[],"links":{},"data":`
	for _, payload := range []string{`null`, `true`, `[]`, `{}`, `{"hits":[],"checks":[]}`, `{"Hits":[]}`} {
		if _, err := DecodeResponse([]byte(base + payload + "}")); ErrorCode(err) != "USAGE" {
			t.Error("accepted invalid or mixed result type")
		}
	}
	r, err := DecodeResponse([]byte(base + `{"hits":[]}}`))
	if _, ok := r.Data.(GrepData); err != nil || !ok {
		t.Error("missing concrete grep result")
	}
}

func TestProtocolAlphabets(t *testing.T) {
	for _, tc := range []struct {
		valid   func(string) bool
		yes, no []string
	}{
		{ValidID, []string{"_a.b:c-d", strings.Repeat("a", 96)}, []string{"", ":a", "-a", ".a", "a@1", "é", strings.Repeat("a", 97)}},
		{ValidCommandID, []string{"-0123456789_abcd", strings.Repeat("Z", 64)}, []string{"", "0123456789.abcde", "0123456789:abcde", strings.Repeat("Z", 65)}},
		{ValidRef, []string{"G_A-b:rules@1.0#p.1", "G:rules#1"}, []string{"", "0:rules#1", "G:#1", "G:rules@#1", "G:rules##", "G:rules#"}},
	} {
		for _, s := range tc.yes {
			if !tc.valid(s) {
				t.Errorf("rejected %q", s)
			}
		}
		for _, s := range tc.no {
			if tc.valid(s) {
				t.Errorf("accepted %q", s)
			}
		}
	}
}

func TestProtocolErrorExits(t *testing.T) {
	for exit, codes := range [][]string{
		ExitInternal:   {"INTERNAL", "OUTCOME_UNKNOWN", "STORE_FAULT", "RULES_PINNED", "PROVIDER_FAULT"},
		ExitRejected:   {"ID_REUSE", "EXISTS", "UNDO_FLOOR", "BAD_CURSOR", "UNKNOWN_REF", "UNSUPPORTED", "LEASE_HELD", "ORDER_BLOCKED", "CONFIRM_REQUIRED"},
		ExitStaleBasis: {"STALE_BASIS"},
		ExitNotYours:   {"NOT_YOURS"},
		ExitUsage:      {"USAGE", "MISSING_COMMAND_ID"},
	} {
		for _, code := range codes {
			r := Failure(code)
			if r.ExitCode() != exit || r.Reject.Code != code || !validRefs(r.Reject.RuleRef) {
				t.Errorf("bad protocol failure for %s", code)
			}
		}
	}
	if ExitCode("") != ExitOK || ExitCode("GAME.ILLEGAL") != ExitRejected || Failure("untrusted").Reject.Code != "INTERNAL" {
		t.Error("wrong success, game rejection or fallback mapping")
	}
}

func TestPolicyScalarBinding(t *testing.T) {
	const prefix = `{"cmd":"table","v":1,"match":"m","seat":"A","op":"configure","commandId":"demo_policy_0001","policy":{"overrides":{"p":"L1"},"orders":[{"kind":"bid","field":"amount","source":"slot",`
	r, err := DecodeRequest([]byte(prefix + `"op":"le","value":-2}]}}`))
	if err != nil || r.Policy.Orders[0].Value != int64(-2) || r.Policy.Overrides["p"] != "L1" {
		t.Fatal("lost typed policy")
	}
	for _, tail := range []string{`"op":"eq","value":[]`, `"op":"ge","value":"2"`, `"op":"excludes","value":"?"`, `"op":"unknown","value":true`} {
		if _, err := DecodeRequest([]byte(prefix + tail + `}]}}`)); err == nil {
			t.Error("accepted invalid order")
		}
	}
}
