package table

import (
	"maps"
	"slices"

	"bge.invalid/engine/kernel/wire"
)

type room struct {
	Channel    wire.Channel
	Generation int64
	Messages   []wire.Message
}

// ChannelsLocked installs the complete public room configuration. A window
// change keeps the audience. A new audience gets a fresh private generation
// and its own local sequence, even when the public ID is reused.
func (s *Service) ChannelsLocked(channels []wire.Channel) string {
	if s.frozen {
		return fault
	}
	next := s.state
	next.Rooms = make(map[string]room, len(channels))
	for _, ch := range channels {
		if !validID(ch.ID) || !validID(ch.Window) || next.Rooms[ch.ID].Generation != 0 || len(ch.Members) == 0 {
			return "USAGE"
		}
		switch ch.Kind {
		case "bilateral", "bloc", "staff", "public":
		default:
			return "USAGE"
		}
		ch.Remaining = nil
		ch.Members = slices.Clone(ch.Members)
		slices.Sort(ch.Members)
		for i, id := range ch.Members {
			if !validID(id) || i > 0 && ch.Members[i-1] == id {
				return "USAGE"
			}
		}
		rm := s.state.Rooms[ch.ID]
		if rm.Channel.Kind != ch.Kind || !slices.Equal(rm.Channel.Members, ch.Members) {
			next.Serial++
			rm = room{Generation: next.Serial}
		}
		rm.Channel = ch
		next.Rooms[ch.ID] = rm
	}
	return s.save(next, nil)
}

func (rm room) member(seat string) bool {
	_, ok := slices.BinarySearch(rm.Channel.Members, seat)
	return ok
}

// Shifting rooms, retiring endpoints and replacing grants must never
// replenish a seat's allowance in the same kind of channel and window.
func quotaKey(ch wire.Channel) string { return ch.Kind + "/" + ch.Window }

func (st seat) remaining(ch wire.Channel, role Role) *int64 {
	if role == Principal || ch.Kind == "staff" {
		return nil
	}
	limit := 2
	if ch.Kind == "public" {
		limit = 1
	}
	n := int64(max(0, limit-st.Sent[quotaKey(ch)]))
	return &n
}

func (s *Service) channels(b Binding, st seat) []wire.Channel {
	out := []wire.Channel{}
	for _, key := range slices.Sorted(maps.Keys(s.state.Rooms)) {
		rm := s.state.Rooms[key]
		if !rm.member(b.Seat) {
			continue
		}
		ch := rm.Channel
		ch.Members = slices.Clone(ch.Members)
		ch.Remaining = st.remaining(ch, b.Role)
		out = append(out, ch)
	}
	return out
}

// The caller checks membership under the match lock before both delivery
// and dedupe. IDs are contiguous and one-based within a generation.
func (rm room) inbox(after int64) wire.InboxData {
	out := wire.InboxData{After: after, Messages: []wire.Message{}}
	if after < int64(len(rm.Messages)) {
		out.Messages = slices.Clone(rm.Messages[after:min(after+50, int64(len(rm.Messages)))])
		out.After = out.Messages[len(out.Messages)-1].MessageID
	}
	return out
}

func (next *snapshot) send(r wire.Request, st *seat, role Role) (wire.Data, string) {
	rm := next.Rooms[r.Channel]
	if rm.Channel.Window != r.Window {
		return nil, "UNSUPPORTED"
	}
	if n := st.remaining(rm.Channel, role); n != nil {
		if *n == 0 {
			return nil, blocked
		}
		st.Sent = maps.Clone(st.Sent)
		st.Sent[quotaKey(rm.Channel)]++
	}
	id := int64(len(rm.Messages)) + 1
	msg := wire.Message{MessageID: id, Window: r.Window, Seat: r.Seat, Text: r.Text}
	rm.Messages = append(slices.Clip(rm.Messages), msg)
	next.Rooms = maps.Clone(next.Rooms)
	next.Rooms[r.Channel] = rm
	return wire.SendData{MessageID: id, Ack: wire.Ack{CommandID: r.CommandID}}, ""
}
