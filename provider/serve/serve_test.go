package serve

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/game"
	"bge.invalid/engine/provider/examples"
	"bge.invalid/engine/wire"
)

func TestRejectBridge(t *testing.T) {
	err := fmt.Errorf("private: %w", game.Reject("DENY", "kind", wire.Refs{"DEMO:rules#1"}))
	r := denial(err)
	if r == nil || r.Code != "DENY" || r.Slot != "kind" || len(r.RuleRef) != 1 || r.RuleRef[0] != "DEMO:rules#1" {
		t.Fatal("lost denial")
	}
	if denial(fmt.Errorf("rule rejection")) != nil {
		t.Fatal("matched by error text")
	}
}

func TestIllegalNesting(t *testing.T) {
	f := demo.Factory()
	info := Info{Version: 1, Versions: f.Versions, Privacy: f.Privacy}
	const hello = `{"id":1,"op":"hello","args":{}}` + "\n"
	const setup = `{"id":2,"op":"setup","args":{"config":{"scenario":"single","seats":["A"],"variants":{}}}}` + "\n"
	const reduce = `{"id":3,"op":"reduce","args":{"state":null,"fact":{"kind":"genesis","ver":1,"ruleRef":["DEMO:rules#1"],"audience":[],"body":{}}}}` + "\n"
	const done = `{"cb":1,"ok":true,"ret":{}}` + "\n"
	const bye = `{"id":4,"op":"bye","args":{}}` + "\n"
	good := hello + setup + reduce + done + bye
	run := func(lines string) error {
		return Serve[string](examples.Demo{}, info, strings.NewReader(lines), new(bytes.Buffer))
	}
	if err := run(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		setup + hello, hello + hello, hello + setup + done + bye,
		hello + setup + bye, hello + setup + reduce + reduce + done + bye,
		strings.Replace(good, `"id":3`, `"id":4`, 1),
		strings.Replace(good, `"cb":1`, `"cb":2`, 1),
		strings.Replace(good, done, `{"cb":1,"ok":false,"stop":true}`+"\n", 1),
		strings.Replace(good, `"audience":[]`, `"audience":["A"]`, 1),
		strings.Replace(good, `"state":null`, `"state":{"ver":1,"position":"play"}`, 1),
		strings.Replace(good, `"op":"reduce"`, `"op":"status"`, 1),
		strings.Replace(good, `"op":"bye"`, `"op":"hello"`, 1),
	} {
		if run(bad) == nil {
			t.Fatal("accepted illegal interleaving")
		}
	}
}
