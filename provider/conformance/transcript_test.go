package conformance

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"bge.invalid/engine/provider/remote"
	"bge.invalid/engine/provider/serve"
)

func TestTranscript(t *testing.T) {
	t.Setenv("BGE_PROVIDER_TEST_CANARY", canary)
	transcript := recordDemo(t, "m1", "demo", [32]byte{7, 6, 5})
	other := recordDemo(t, "unrelated", "other", [32]byte{91, 92, 93})
	if len(transcript) == 0 || !bytes.Equal(transcript, other) {
		t.Fatal("match, command IDs or seed reached DEMO")
	}
	doc, err := os.ReadFile("../PROTOCOL.md")
	check(t, err)
	if !bytes.Contains(bytes.ReplaceAll(doc, []byte("\r\n"), []byte("\n")), transcript) {
		t.Fatal("protocol transcript differs")
	}
}

func recordDemo(t *testing.T, match, prefix string, seed [32]byte) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wire")
	f, closeChild, err := remote.OpenManaged(childSpec("record", path))
	check(t, err)
	defer closeChild()
	r := vectors(t)
	cr, finish := r("new"), r("commit")
	cr.Match, finish.Match = match, match
	cr.CommandID, finish.CommandID = prefix+"_create_0001", prefix+"_finish_0001"
	e, err := f.Open(match, *cr.Config, seed)
	check(t, err)
	publish(t, e.Prepare(cr, nil))
	publish(t, e.Prepare(finish, nil))
	check(t, closeChild())
	transcript, err := os.ReadFile(path)
	check(t, err)
	return transcript
}

func TestChangedReadAfterEmit(t *testing.T) {
	const start = `{"id":1,"op":"hello","args":{}}
{"id":2,"op":"setup","args":{"config":{"scenario":"single","seats":["A"],"variants":{}}}}
{"cb":1,"ok":true,"ret":{"state":null}}
{"id":3,"op":"reduce","args":{"state":null,"fact":{"kind":"genesis","ver":1,"ruleRef":["DEMO:rules#1"],"audience":[],"body":{}}}}
{"cb":2,"ok":true,"ret":{}}
{"cb":3,"ok":true,"ret":{"state":{"position":"play","ver":1}}}
{"id":4,"op":"bye","args":{}}
`
	for _, change := range []bool{false, true} {
		in := []byte(start)
		if change {
			in = bytes.Replace(in, []byte("play"), []byte("terminal"), 1)
		}
		err := serve.Serve[string](readAfterEmit{}, info(), bytes.NewReader(in), new(bytes.Buffer))
		if (err != nil) != change {
			t.Fatal("read state guard", err)
		}
	}
}
