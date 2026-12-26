package replay

import (
	"encoding/json"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

// DESIGN 3.6, with the optional next commands omitted. Keep the literal
// terminal hash from the example, and derive creation's from its given View.
const (
	headerJSON = `{"v":1,"game":"DEMO","match":"m1","seat":"A","privacy":"certified","scope":"terminal","frames":[`
	binding    = `"v":1,"match":"m1","seat":"A",`
	play       = `"v":1,"ok":true,"rev":1,"now":{"yours":["p1"],"waitingOn":[],"where":["play"]},"next":[],"links":{},`
	terminal   = `"v":1,"ok":true,"rev":2,"now":{"yours":[],"waitingOn":[],"where":["terminal"]},"next":[],"links":{},`
	promptView = `{"entities":[],"zones":[],"tracks":[],"panels":[],"prompts":[{"id":"p1","ver":1,"seat":"A","join":"ordered","tags":["forced"],"ruleRef":["DEMO:rules#1"]}]}`
	finalView  = `{"entities":[],"zones":[],"tracks":[],"panels":[],"prompts":[]}`
	viewData   = `"data":{"view":` + promptView + `,"controls":[],"privacy":"certified"}`
	path       = `[{"name":"kind","ids":["finish"]}]`
	action     = `"basis":"p1@1","action":{"kind":"finish","path":` + path + `}`
	ended      = `{"kind":"ended","source":"engine","ruleRef":["DEMO:rules#1"],"fields":{}}`
	stream     = `[{"eventId":2,"rev":2,"event":` + ended + `}]`
	finish     = `"cmd":"commit","commandId":"demo_finish_0001",` + action
	result     = `"receipt":{"commandId":"demo_finish_0001","rev":2,"events":[2,2],"viewHash":"sha256:a9aa1c7908d5f301380857af66fa90ec54c4fdada6c8f6d722664013a66ba8e9"},"data":{"view":` + finalView + `,"events":` + stream + `}`
)

func pair(request, response string) string {
	return `{"request":{` + binding + request + `},"response":{` + response + `}}`
}

func demo(t *testing.T) []string {
	t.Helper()
	hash, err := wire.Digest(json.RawMessage(promptView))
	if err != nil {
		t.Fatal(err)
	}
	return []string{
		pair(`"cmd":"new","game":"DEMO","commandId":"demo_create_0001","config":{"scenario":"single","seats":["A"],"variants":{}}`, play+`"receipt":{"commandId":"demo_create_0001","rev":1,"events":[1,1],"viewHash":"`+hash+`"},`+viewData),
		pair(`"cmd":"view"`, play+viewData),
		pair(`"cmd":"expand","basis":"p1@1"`, play+`"data":{"node":{"slot":{"name":"kind","kind":"enum","ruleRef":["DEMO:rules#1"]},"options":[{"id":"finish","label":"Finish","path":`+path+`,"leaf":true}],"total":1,"cursor":null,"completeness":"exact"}}`),
		pair(`"cmd":"preview",`+action, play+`"data":{"events":[`+ended+`],"stop":null,"irreversible":false}`),
		pair(finish, terminal+result),
	}
}

func sample(frames []string) string {
	return headerJSON + strings.Join(frames, ",") + "]}\n"
}

func TestDemo(t *testing.T) {
	frames := demo(t)
	retry := pair(finish, terminal+`"replayed":true,`+result)
	stale := pair(`"cmd":"commit","commandId":"demo_finish_0002",`+action, strings.Replace(terminal, "true", "false", 1)+`"reject":{"code":"STALE_BASIS","ruleRef":["BGE:wire#basis"],"slot":null,"message":"This prompt has closed.","fix":["bge view -m m1 -s A"]}`)
	log := pair(`"cmd":"log","after":1`, terminal+`"data":{"events":`+stream+`,"after":2}`)
	wait := pair(`"cmd":"wait","timeout":100`, terminal+`"data":{"timedOut":false,"view":`+finalView+`}`)
	for _, extra := range []string{"", retry, stale, log, wait} {
		if extra != "" {
			frames = append(frames, extra)
		}
		if _, ok := decode([]byte(sample(frames))); !ok {
			t.Fatalf("rejected %d-frame sample", len(frames))
		}
	}
	partial := strings.ReplaceAll(sample(demo(t)), `"terminal"`, `"opening"`)
	if _, ok := decode([]byte(strings.ReplaceAll(partial, "certified", "uncertified"))); !ok {
		t.Fatal("rejected nonterminal recording")
	}
}

// Synthetic wire examples exercise the write verbs without a game catalog.
func TestOtherWriteVerbs(t *testing.T) {
	frames := demo(t)
	draft := strings.ReplaceAll(sample(frames), `"finish"`, `"draft.seal"`)
	draft = strings.Replace(draft, `"cmd":"commit"`, `"cmd":"draft"`, 1)
	if _, ok := decode([]byte(draft)); !ok {
		t.Fatal("draft seal rejected")
	}

	undoPath := `[{"name":"kind","ids":["undo"]},{"name":"to","number":1}]`
	expansion := strings.ReplaceAll(strings.ReplaceAll(frames[2], path, undoPath), `"finish"`, `"undo"`)
	expansion = strings.ReplaceAll(strings.Replace(expansion, play, terminal, 1), "p1@1", "ctl.undo@2")
	view := pair(`"cmd":"view"`, terminal+`"data":{"view":`+finalView+`,"controls":[{"kind":"undo","basis":"ctl.undo@2"}],"privacy":"certified"}`)
	preview := pair(`"cmd":"preview","basis":"ctl.undo@2","action":{"kind":"undo","path":`+undoPath+`}`, terminal+`"data":{"events":[],"irreversible":false,"stop":null}`)
	action := `"cmd":"undo","basis":"ctl.undo@2","commandId":"demo_revert_0001","to":1`
	restored := strings.Replace(promptView, `"ver":1`, `"ver":2`, 1)
	hash, err := wire.Digest(json.RawMessage(restored))
	if err != nil {
		t.Fatal(err)
	}
	undo := pair(action, strings.Replace(play, `"rev":1`, `"rev":3`, 1)+`"receipt":{"commandId":"demo_revert_0001","rev":3,"events":[3,3],"viewHash":"`+hash+`"},"data":{"view":`+restored+`,"events":[{"eventId":3,"rev":3,"event":{"kind":"restored","source":"engine","ruleRef":["BGE:wire#control"],"fields":{}}}]}`)
	src := strings.Replace(sample(append(frames, view, expansion, preview, undo)), `"scope":"terminal"`, `"scope":"opening"`, 1)
	if _, ok := decode([]byte(src)); !ok {
		t.Fatal("undo rejected")
	}
	if _, ok := decode([]byte(strings.Replace(src, `"to":1`, `"to":2`, 1))); ok {
		t.Fatal("accepted a different undo target")
	}
}

func TestRejectInvalidRecordings(t *testing.T) {
	frames := demo(t)
	good := sample(frames)
	bad := map[string]string{
		"bom": "\ufeff" + good, "extra value": good + "{}", "array": "[" + good + "]", "empty": sample(nil),
		"truncated": good[:len(good)-3], "no write": sample(append(frames[:4:4], frames[1])),
		"out of order":                 sample([]string{frames[0], frames[2], frames[1], frames[3], frames[4]}),
		"duplicate creation":           sample(append(frames, frames[0])),
		"repeat without replay marker": sample(append(frames, frames[4])),
		"altered retry":                sample(append(frames, pair(finish, strings.Replace(terminal, `"next":[]`, `"next":["bge view"]`, 1)+`"replayed":true,`+result))),
		"changed event":                sample(append(frames, pair(`"cmd":"log","after":1`, terminal+`"data":{"events":`+strings.Replace(stream, "ended", "other", 1)+`,"after":2}`))),
		"foreign hint":                 strings.Replace(good, `"next":[]`, `"next":["bge view -m m1 -s B"]`, 1),
		"table":                        sample(append(frames, pair(`"cmd":"table","op":"status"`, terminal+`"data":{"leaseMs":0,"delegated":false,"policy":{"enabled":false,"level":"L2","overrides":{},"orders":[]},"channels":[]}`))),
		"log cursor":                   sample(append(frames, pair(`"cmd":"log","after":0`, terminal+`"data":{"events":`+stream+`,"after":2}`))),
	}
	for name, change := range map[string][2]string{
		"utf8": {"Finish", "\xff"}, "unpaired": {"Finish", `\ud800`},
		"duplicate": {`"v":1`, `"v":1,"\u0076":1`}, "case": {`"scope"`, `"Scope"`},
		"duplicate response key": {`"ok":true`, `"ok":false,"ok":true`},
		"unknown root":           {`"v":1`, `"raw":{},"v":1`}, "wrong version": {`"v":1`, `"v":2`},
		"number spelling": {`"v":1`, `"v":1.0`}, "invalid id": {`"m1"`, `"../"`},
		"game": {`"DEMO"`, `"OTHER"`}, "seat": {binding, strings.Replace(binding, `"A"`, `"B"`, 1)},
		"match": {`"m1"`, `"m2"`}, "privacy": {"certified", "uncertified"},
		"foreign prompt": {`"ver":1,"seat":"A"`, `"ver":1,"seat":"B"`},
		"extra exit":     {`"request":`, `"exit":3,"request":`}, "extra response": {`"ok":true`, `"ok":true,"exit":0`},
		"second frame key": {`"response":`, `"response":{},"response":`},
		"seed":             {`"variants":{}`, `"variants":{"seedHex":"test"}`},
		"raw in event":     {`"fields":{}`, `"fields":{"raw_state":"test"}`},
		"selector":         {`"next":[]`, `"next":["bge serve --endpoint=local"]`},
		"verb":             {`"cmd":"view"`, `"cmd":"log"`},
		"basis":            {"p1@1", "p2@1"}, "write id": {`"demo_finish_0001"`, `"demo_finish_0002"`},
		"short id": {"demo_create_0001", "tiny"}, "hash": {"a9aa1c79", "b9aa1c79"},
		"write event range": {"[2,2]", "[1,2]"}, "event id": {`"eventId":2`, `"eventId":1`},
		"terminal":         {`"scope":"terminal"`, `"scope":"opening"`},
		"terminal prompts": {`"yours":[]`, `"yours":["p1"]`},
		"false terminal":   {`["terminal"]`, `["play"]`}, "retry without original": {result, `"replayed":true,` + result},
		"write mismatch": {finish, strings.ReplaceAll(finish, `"finish"`, `"other"`)},
	} {
		bad[name] = strings.Replace(good, change[0], change[1], 1)
	}
	for name, src := range bad {
		t.Run(name, func(t *testing.T) {
			if src == good {
				t.Fatal("test did not change sample")
			}
			if _, ok := decode([]byte(src)); ok {
				t.Fatal("accepted invalid recording")
			}
		})
	}
}
