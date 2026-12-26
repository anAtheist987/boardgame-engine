package proto

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"bge.invalid/engine/wire"
)

func TestRecord(t *testing.T) {
	const good = `{"id":1,"ok":true,"ret":{}}`
	for _, bad := range []string{
		good, "\xef\xbb\xbf" + good + "\n", good + "\r\n", good + good + "\n", "\n",
		`{"id":1,"ok":true,"ret":{"x":{"a":0,"\u0061":1}}}` + "\n",
		`{"id":1,"ok":true,"ret":{},"ID":1}` + "\n",
		`{"id":1,"ok":true,"ret":{},"extra":0}` + "\n",
		`{"id":1,"ok":false,"fault":"\ud800"}` + "\n",
		`{"id":1,"ok":false,"fault":"` + "\xff" + `"}` + "\n",
		`{"id":1,"ok":true,"ret":null}` + "\n",
		`{"id":1,"ok":true,"ret":{},"stop":false}` + "\n",
		`{"id":1,"ok":false,"stopped":true,"fault":"oops"}` + "\n",
		`{"id":1,"ok":false,"reject":{"code":"X","slot":null,"ruleRef":["DEMO:rules#1"]}}` + "\n",
		`{"id":1,"ok":false,"reject":{"code":"X","ruleRef":[]}}` + "\n",
		`{"id":1,"ok":false,"stop":true}` + "\n",
		`{"cb":1,"ok":false,"stopped":true}` + "\n",
		`{"id":1,"cb":1,"op":"setup","args":{}}` + "\n",
		`{"cb":1,"call":"read","args":{}}` + "\n",
		`{"cb":1,"parent":0,"call":"read","args":{}}` + "\n",
		`{"cb":1,"parent":-1,"call":"read","args":{}}` + "\n",
		`{"cb":1,"parent":2,"ok":true,"ret":{}}` + "\n",
		`{"id":1,"parent":2,"op":"setup","args":{}}` + "\n",
		`{"id":1,"op":"setup","args":{},"ok":true,"ret":{}}` + "\n",
		`{"id":1,"ok":true,"ret":{"v":-0}}` + "\n",
		`{"id":1,"ok":true,"ret":{"v":1.5}}` + "\n",
		`{"id":9007199254740992,"ok":true,"ret":{}}` + "\n",
	} {
		if _, err := New(strings.NewReader(bad), io.Discard).Read(); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, size := range []int{len(good), MaxBytes, MaxBytes + 1} {
		line := strings.Repeat(" ", size-len(good)) + good + "\n"
		var buf bytes.Buffer
		c := New(strings.NewReader(line), &buf)
		m, err := c.Read()
		if size > MaxBytes {
			if err == nil {
				t.Fatal("accepted oversized record")
			}
		} else if err != nil || c.Write(m) != nil || buf.String() != good+"\n" {
			t.Fatal("valid framing", size)
		}
	}
}

func TestStrictDTO(t *testing.T) {
	for _, raw := range []string{
		`{"event":{"kind":"ok","source":"engine","ruleRef":[],"fields":{},"extra":0}}`,
		`{"event":{"kind":"ok","source":"engine","ruleRef":[],"fields":{"nested":{}}}}`,
		`{"Event":null}`, `{}`, `{"event":null,"extra":0}`,
	} {
		if Decode([]byte(raw), &Event{}) == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	var e Event
	if Decode([]byte(`{"event":{"kind":"ok","source":"engine","ruleRef":[],"fields":{"n":9007199254740991}}}`), &e) != nil ||
		e.Event.Fields["n"] != int64(wire.MaxInt) {
		t.Fatal("lost integer type or precision")
	}
	for _, raw := range []string{`{"b":1,"a":2}`, `{ "x":0}`, `{"x":"\n"}`, `{"a":1,"a":2}`} {
		if ValidState([]byte(raw)) {
			t.Fatal("accepted noncanonical state")
		}
	}
	if !ValidState([]byte(`{"x":"\u000a"}`)) {
		t.Fatal("control escape")
	}
}
