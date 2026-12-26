package client

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"bge.invalid/engine/kernel/wire"
)

func TestFlagPackets(t *testing.T) {
	t.Chdir(t.TempDir())
	const config = `{"scenario":"single","seats":["A"],"variants":{}}`
	const path = `[{"name":"kind","ids":["draft.remove"]},{"name":"itemId","ids":["row2"]}]`
	const action = `{"kind":"draft.remove","path":` + path + `}`
	const finish = `{"kind":"finish","path":[{"name":"kind","ids":["finish"]}]}`
	for name, contents := range map[string]string{
		"setup": config, "edit": path, "preview": action, "policy": `{"enabled":true}`, "finish": finish,
	} {
		if err := os.WriteFile(name, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ cli, packet string }{
		{"new -m m -s A --game DEMO --config setup --command-id demo_create_0001",
			`{"v":1,"cmd":"new","game":"DEMO","config":` + config + `,"commandId":"demo_create_0001","match":"m","seat":"A"}`},
		{"expand -m m -s A --basis p7@3",
			`{"v":1,"cmd":"expand","match":"m","seat":"A","basis":"p7@3","path":[],"cursor":null}`},
		{"preview -m m -s A --basis p7@3 --action preview",
			`{"v":1,"cmd":"preview","match":"m","seat":"A","basis":"p7@3","action":` + action + `}`},
		{"commit -m m -s A --basis p1@1 --command-id demo_finish_0001 --action finish",
			`{"v":1,"cmd":"commit","match":"m","seat":"A","basis":"p1@1","commandId":"demo_finish_0001","action":` + finish + `}`},
		{"draft -m m -s A --basis p7@3 --command-id demo_remove_0001 remove --path edit",
			`{"v":1,"cmd":"draft","match":"m","seat":"A","basis":"p7@3","commandId":"demo_remove_0001","action":` + action + `}`},
		{"undo -m m -s A --basis ctl.undo@5 --command-id demo_revert_0001 --to 0",
			`{"v":1,"cmd":"undo","match":"m","seat":"A","basis":"ctl.undo@5","commandId":"demo_revert_0001","to":0}`},
		{"wait -m m -s A --timeout 60000",
			`{"v":1,"cmd":"wait","match":"m","seat":"A","timeout":60000}`},
		{"log -m m -s A --limit 200",
			`{"v":1,"cmd":"log","match":"m","seat":"A","after":0,"limit":200}`},
		{"rule DEMO --grep=--text --regex",
			`{"v":1,"cmd":"rule","game":"DEMO","grep":"--text","regex":true}`},
		{"why -m m -s A --event 2",
			`{"v":1,"cmd":"why","match":"m","seat":"A","eventId":2}`},
		{"table configure -m m -s A --command-id demo_config_0001 --policy policy",
			`{"v":1,"cmd":"table","op":"configure","match":"m","seat":"A","commandId":"demo_config_0001","policy":{"enabled":true}}`},
		{"table status -m m -s A",
			`{"v":1,"cmd":"table","op":"status","match":"m","seat":"A"}`},
		{"table activity -m m -s A --command-id demo_speech_0001 --input speech",
			`{"v":1,"cmd":"table","op":"activity","match":"m","seat":"A","commandId":"demo_speech_0001","input":"speech"}`},
		{"table revoke -m m -s A --command-id demo_revoke_0001",
			`{"v":1,"cmd":"table","op":"revoke","match":"m","seat":"A","commandId":"demo_revoke_0001"}`},
		{"table send -m m -s A --command-id demo_msg_id_0001 --channel room --window w --text hello",
			`{"v":1,"cmd":"table","op":"send","match":"m","seat":"A","commandId":"demo_msg_id_0001","channel":"room","window":"w","text":"hello"}`},
		{"table inbox -m m -s A --channel room --after 0",
			`{"v":1,"cmd":"table","op":"inbox","match":"m","seat":"A","channel":"room","after":0}`},
	} {
		t.Run(tc.cli, func(t *testing.T) {
			args := strings.Fields(tc.cli)
			f, fc := Parse(args, nil)
			s, sc := Parse([]string{args[0], "--json-stdin"}, strings.NewReader(" \t"+tc.packet+"\r\n"))
			if fc != "" || sc != "" || !reflect.DeepEqual(f.Request, s.Request) {
				t.Fatalf("flag result %q, stdin result %q, expected identical valid requests", fc, sc)
			}
		})
	}
}

func TestInvalidInput(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("bad", []byte(`{"scenario":"a","scenario":"b","seats":["A"],"variants":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, cli := range []string{
		"view -m m -s A --json-stdin", "view -m m -s A -s A", "doctor --unknown yes",
		"doctor --json-stdin --json-stdin", "doctor --help --json-stdin",
		"serve --store dir", "serve --store dir --endpoint addr --human",
		"rule DEMO ref --grep x", "why -m m -s A --ref ref --event 2",
		"log -m m -s A --limit 201", "wait -m m -s A --timeout 0", "wait -m m -s A --timeout 60001",
		"log -m m -s A --after 1e2", "log -m m -s A --after 01",
		"new -m m -s A --game DEMO --config bad --command-id demo_create_0001",
		"undo -m m -s A --basis ctl.undo@5 --command-id demo_revert_0001 --action bad",
		"table inbox -m m -s A --channel room",
	} {
		if _, code := Parse(strings.Fields(cli), strings.NewReader(`{"v":1,"cmd":"doctor"}`)); code != "USAGE" {
			t.Errorf("%s returned %q", cli, code)
		}
	}
	for i, raw := range []string{
		`{"v":1,"cmd":"view","match":"m","seat":"A"}`, `{"v":1,"cmd":"doctor"} {}`,
		`{"v":1,"cmd":"doctor","cmd":"doctor"}`, `{"v":1,"cmd":"doctor","Game":"g"}`,
		"\xef\xbb\xbf" + `{"v":1,"cmd":"doctor"}`, `{"v":1,"cmd":"doctor","game":"\ud800"}`,
		strings.Repeat(" ", wire.MaxRequestBytes) + `{"v":1,"cmd":"doctor"}`,
	} {
		if _, code := Parse([]string{"doctor", "--json-stdin"}, strings.NewReader(raw)); code != "USAGE" {
			t.Errorf("stdin case %d returned %q", i, code)
		}
	}
}
