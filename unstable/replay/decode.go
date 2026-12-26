package replay

import (
	"encoding/json"

	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/kernel/wire"
)

type header struct {
	game, match, seat, privacy, scope string
}

func decode(src []byte) (*recording, bool) {
	// Parse the entire input with the wire codec before encoding/json can
	// collapse duplicate names, repair Unicode or accept a non-integer.
	fixture, err := wire.CanonicalJSON(src)
	if err != nil {
		return nil, false
	}
	var root map[string]json.RawMessage
	var frames []json.RawMessage
	var h header
	var version int
	if json.Unmarshal(src, &root) != nil || len(root) != 7 ||
		json.Unmarshal(root["v"], &version) != nil || version != wire.Version ||
		json.Unmarshal(root["game"], &h.game) != nil || !wire.ValidID(h.game) ||
		json.Unmarshal(root["match"], &h.match) != nil || !wire.ValidID(h.match) ||
		json.Unmarshal(root["seat"], &h.seat) != nil || !wire.ValidID(h.seat) ||
		json.Unmarshal(root["privacy"], &h.privacy) != nil || (h.privacy != "certified" && h.privacy != "uncertified") ||
		json.Unmarshal(root["scope"], &h.scope) != nil || (h.scope != "terminal" && h.scope != "opening") ||
		json.Unmarshal(root["frames"], &frames) != nil || len(frames) < 5 || len(frames) > 4096 {
		return nil, false
	}

	rec := &recording{fixture: fixture}
	history := transcript{header: h, writes: make(map[string]exchange), events: make(map[int64]wire.StreamEvent)}
	for _, raw := range frames {
		var pair map[string]json.RawMessage
		if json.Unmarshal(raw, &pair) != nil || len(pair) != 2 {
			return nil, false
		}
		req, err := wire.DecodeRequest(pair["request"])
		if err != nil || req.Seat != h.seat || req.Match != h.match {
			return nil, false
		}
		resp, err := wire.DecodeResponse(pair["response"])
		if err != nil || !transport.Matches(req, resp) || !history.accept(req, resp) {
			return nil, false
		}
		frame, err := wire.CanonicalJSON(raw)
		if err != nil {
			return nil, false
		}
		rec.frames = append(rec.frames, frame)
	}
	if !history.written || history.terminal != (h.scope == "terminal") {
		return nil, false
	}
	delete(root, "frames")
	root["frameCount"], _ = json.Marshal(len(frames))
	rec.meta, err = wire.Canonical(root)
	return rec, err == nil
}
