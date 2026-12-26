package replay

import (
	"strings"

	"bge.invalid/engine/kernel/wire"
)

var fieldSeparators = strings.NewReplacer("_", "", "-", "", ".", "", ":", "")

// Fields are the only open maps in the allowed DTOs. Reserve private input
// names there too. A synthetic fixture still needs human review of its text.
func publicFields(fields wire.Fields) bool {
	for k := range fields {
		switch strings.ToLower(fieldSeparators.Replace(k)) {
		case "raw", "rawdata", "rawstate", "rawevent", "rawevents", "rawbytes", "statehash", "privatestate",
			"seed", "seedhex", "privateseed", "rng", "rngseed", "randomtrace",
			"secret", "token", "accesstoken", "credential", "credentials", "password", "apikey",
			"grant", "grantid", "endpoint", "adminendpoint", "store", "storepath", "booktext":
			return false
		}
	}
	return true
}

func publicReply(q wire.Request, r wire.Response) bool {
	hints := append([]string{r.Links.View, r.Links.Rule}, r.Next...)
	if r.Reject != nil {
		hints = append(hints, r.Reject.Fix...)
	}
	for _, hint := range hints {
		args := strings.Fields(hint)
		for i, arg := range args {
			name, _, _ := strings.Cut(arg, "=")
			switch name {
			case "-m", "--match":
				if i+1 >= len(args) || args[i+1] != q.Match {
					return false
				}
			case "-s", "--seat":
				if i+1 >= len(args) || args[i+1] != q.Seat {
					return false
				}
			case "--store", "--endpoint", "--grant", "--seed", "--token", "--replay", "--listen":
				return false
			}
		}
	}
	var events []wire.StreamEvent
	switch d := r.Data.(type) {
	case wire.WriteData:
		events = d.Events
	case wire.LogData:
		events = d.Events
	case wire.PreviewData:
		for _, e := range d.Events {
			if !publicFields(e.Fields) {
				return false
			}
		}
	}
	for _, e := range events {
		if !publicFields(e.Event.Fields) {
			return false
		}
	}
	return true
}
