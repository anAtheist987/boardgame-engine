package bgecmd

import (
	"encoding/json"
	"io"

	"bge.invalid/engine/wire"
)

// These are request shapes. The seat's current view and expansion supply the
// actual basis, permissions and options. Help never loads a game or opens a seat.
type requestHelp struct {
	Command  string            `json:"cmd"`
	Next     string            `json:"next"`
	Examples []json.RawMessage `json:"examples"`
}

func topic(cmd, next string, examples ...string) requestHelp {
	h := requestHelp{Command: cmd, Next: next}
	for _, e := range examples {
		h.Examples = append(h.Examples, json.RawMessage(e))
	}
	return h
}

const finish = `"action":{"kind":"finish","path":[{"name":"kind","ids":["finish"]}]}`

var topics = []requestHelp{
	topic("view", "Read data.view.prompts. Combine id and ver as id@ver for expand. With no prompt, check controls and terminal status before waiting.",
		`{"v":1,"cmd":"view","match":"m1","seat":"A"}`),
	topic("expand", "Follow data.node.options. Expand a longer prefix until a leaf. To page, repeat the same basis and path with data.node.cursor.",
		`{"v":1,"cmd":"expand","match":"m1","seat":"A","basis":"p1@1","path":[]}`),
	topic("preview", "Check events, irreversible and stop. A stop reveals only the prefix. Commit only the action you chose, using this same basis.",
		`{"v":1,"cmd":"preview","match":"m1","seat":"A","basis":"p1@1",`+finish+`}`),
	topic("commit", "Save the receipt. Refresh view after a replay or stale basis.",
		`{"v":1,"cmd":"commit","match":"m1","seat":"A","basis":"p1@1","commandId":"demo_finish_0001",`+finish+`}`),
	topic("wait", "Use a timeout of 1 to 60000 milliseconds. Supply the last seat revision as after. Refresh view on change.",
		`{"v":1,"cmd":"wait","match":"m1","seat":"A","after":1,"timeout":1500}`),
	topic("log", "Read visible events after an event ID, up to 200 per page. Ask why about a visible event.",
		`{"v":1,"cmd":"log","match":"m1","seat":"A","after":0,"limit":50}`),
	topic("why", "Follow the returned citations with rule.",
		`{"v":1,"cmd":"why","match":"m1","seat":"A","eventId":2}`,
		`{"v":1,"cmd":"why","match":"m1","seat":"A","ref":"DEMO:rules#1"}`),
	topic("rule", "Search a book with grep or pass an exact ref from a citation.",
		`{"v":1,"cmd":"rule","game":"DEMO","grep":"finish"}`,
		`{"v":1,"cmd":"rule","game":"DEMO","ref":"DEMO:rules#1"}`),
	topic("new", "Use the creator binding and a title configuration containing that seat. Read view after creation.",
		`{"v":1,"cmd":"new","match":"m1","seat":"A","commandId":"demo_create_0001","game":"DEMO","config":{"scenario":"single","seats":["A"],"variants":{}}}`),
	topic("draft", "Follow the offered draft path. Refresh the prompt after each edit.",
		`{"v":1,"cmd":"draft","match":"m2","seat":"A","basis":"p7@3","commandId":"demo_remove_0001","action":{"kind":"draft.remove","path":[{"name":"kind","ids":["draft.remove"]},{"name":"itemId","ids":["row2"]}]}}`),
	topic("undo", "Use the offered control basis and an allowed target revision. Refresh view after undo.",
		`{"v":1,"cmd":"undo","match":"m3","seat":"A","basis":"ctl.undo@5","commandId":"demo_revert_0001","to":4}`),
	topic("doctor", "Check the reported capabilities. Verify a known citation separately with rule.",
		`{"v":1,"cmd":"doctor"}`),
	topic("table", "Read status before changing the table. Use only channels and windows granted to your seat.",
		`{"v":1,"cmd":"table","match":"m1","seat":"A","op":"status"}`,
		`{"v":1,"cmd":"table","match":"m1","seat":"A","op":"activity","commandId":"demo_speech_0001","input":"speech"}`,
		`{"v":1,"cmd":"table","match":"m1","seat":"A","op":"configure","commandId":"demo_policy_0001","policy":{}}`,
		`{"v":1,"cmd":"table","match":"m1","seat":"A","op":"revoke","commandId":"demo_revoke_0001"}`,
		`{"v":1,"cmd":"table","match":"m1","seat":"A","op":"send","commandId":"demo_send_000001","channel":"public","window":"w1","text":"Ready."}`,
		`{"v":1,"cmd":"table","match":"m1","seat":"A","op":"inbox","channel":"public","after":0}`),
}

func wireHelp(out io.Writer, name string) int {
	send := func(v any, code int) int {
		if err := json.NewEncoder(out).Encode(v); err != nil {
			return wire.ExitInternal
		}
		return code
	}
	var commands []string
	for _, h := range topics {
		if name == h.Command {
			reply := struct {
				requestHelp
				Run   string `json:"run"`
				Retry string `json:"retry,omitempty"`
			}{requestHelp: h, Run: "bge " + name + " --json-stdin"}
			for _, example := range h.Examples {
				r, err := wire.DecodeRequest(example)
				if err != nil {
					return wire.ExitInternal
				}
				if r.IsWrite() {
					reply.Retry = "Use a fresh commandId per write (16-64 ASCII letters, digits, _ or -). After OUTCOME_UNKNOWN retry only the identical request on the same binding."
					break
				}
			}
			return send(reply, wire.ExitOK)
		}
		commands = append(commands, h.Command)
	}
	if name != "" {
		return send(map[string]string{"error": "Unknown wire command", "next": "bge help --json"}, wire.ExitUsage)
	}
	return send(map[string]any{
		"wire": wire.Version, "commands": commands, "next": "bge help view --json",
		"input":           "Send one UTF-8 JSON line to bge <cmd> --json-stdin from the seat directory. Replace example values with your own.",
		"maxRequestBytes": wire.MaxRequestBytes,
	}, wire.ExitOK)
}
