package transport

import "bge.invalid/engine/kernel/wire"

// Matches checks the request-dependent part of a decoded reply. In particular
// a well-formed envelope alone cannot confirm a particular write.
func Matches(req wire.Request, r wire.Response) bool {
	if r.V != wire.Version || (r.Replayed && !req.IsWrite()) {
		return false
	}
	if !r.OK {
		return r.Reject != nil && r.Data == nil && r.Receipt == nil
	}
	if r.Reject != nil || (r.Receipt != nil) != (req.IsWrite() && req.Cmd != "table") {
		return false
	}
	switch data := r.Data.(type) {
	case wire.ViewData:
		return req.Cmd == "view" || (req.Cmd == "new" && receiptMatches(req, r, data.View))
	case wire.WriteData:
		if req.Cmd != "draft" && req.Cmd != "commit" && req.Cmd != "undo" {
			return false
		}
		if !receiptMatches(req, r, data.View) || int64(len(data.Events)) != r.Receipt.Events[1]-r.Receipt.Events[0]+1 {
			return false
		}
		for i, e := range data.Events {
			if e.Rev != r.Rev || e.EventID != r.Receipt.Events[0]+int64(i) {
				return false
			}
		}
		return true
	case wire.WaitData:
		return req.Cmd == "wait"
	case wire.LogData:
		return req.Cmd == "log"
	case wire.PreviewData:
		return req.Cmd == "preview"
	case wire.ExpandData:
		return req.Cmd == "expand"
	case wire.DoctorData:
		return req.Cmd == "doctor"
	case wire.RuleData:
		return req.Cmd == "rule" && req.Grep == nil
	case wire.GrepData:
		return req.Cmd == "rule" && req.Grep != nil
	case wire.WhyData:
		return req.Cmd == "why"
	case wire.StatusData:
		return req.Cmd == "table" && req.Op == "status"
	case wire.InboxData:
		return req.Cmd == "table" && req.Op == "inbox"
	case wire.ActivityData:
		return req.Cmd == "table" && req.Op == "activity" && data.Ack.CommandID == req.CommandID
	case wire.ConfigureData:
		return req.Cmd == "table" && req.Op == "configure" && data.Ack.CommandID == req.CommandID
	case wire.RevokeData:
		return req.Cmd == "table" && req.Op == "revoke" && data.Ack.CommandID == req.CommandID
	case wire.SendData:
		return req.Cmd == "table" && req.Op == "send" && data.Ack.CommandID == req.CommandID
	}
	return false
}

func receiptMatches(req wire.Request, r wire.Response, view wire.View) bool {
	c := r.Receipt
	if c == nil || c.CommandID != req.CommandID || c.Rev != r.Rev || c.Rev < 1 || c.Events[0] < 1 || c.Events[1] < c.Events[0] {
		return false
	}
	if req.Cmd == "new" && (r.Rev != 1 || c.Events[0] != 1) {
		return false
	}
	hash, err := wire.Digest(view)
	return err == nil && hash == c.ViewHash
}
