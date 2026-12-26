// Package client translates local requests and interactive play to the v1 wire.
package client

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/seat/pilot"
)

// Invocation selects local help, a process entry point, or one bound request.
type Invocation struct {
	Help            string
	Store, Endpoint string
	Pilot           *pilot.Config
	Human           bool
	Batch           bool
	Start           string
	Language        *string
	Contents        bool
	Explain         *Item
	Request         wire.Request
}

// Parse returns a protocol code on failure. Never include an argument, file
// name or decoder diagnostic in that code.
func Parse(args []string, stdin io.Reader) (Invocation, string) {
	return Output{Lang: "en"}.Parse(args, stdin)
}

func (o Output) Parse(args []string, stdin io.Reader) (Invocation, string) {
	var inv Invocation
	if slices.Equal(args, []string{"help", "developers"}) {
		inv.Help = o.helpIn("")
		return inv, ""
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "help") {
		inv.Help = PlayerHelp(o.Lang)
		return inv, ""
	}
	if len(args) == 0 || !known(args[0]) {
		return inv, "USAGE"
	}
	cmd, args := args[0], args[1:]
	if cmd == "rule" && len(args) == 2 && slices.Contains(args, "--human") && slices.Contains(args, "--help") {
		args = []string{"--help"}
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "help") {
		inv.Help = o.helpIn(cmd)
		return inv, ""
	}
	inv.Human = cmd != "serve" && slices.Contains(args, "--human")
	flags, pos, ok := split(args)
	if !ok {
		return inv, "USAGE"
	}
	_, expand := flags["--expand-first"]
	_, preview := flags["--preview-first"]
	if expand || preview {
		if inv.Human || expand && cmd != "view" || preview && cmd != "commit" {
			return Invocation{}, "USAGE"
		}
		delete(flags, "--expand-first")
		delete(flags, "--preview-first")
		inv.Batch = true
	}
	if cmd == "lang" {
		delete(flags, "--human")
		if len(flags) != 0 || len(pos) > 1 || o.JSON || len(pos) == 1 && pos[0] == "" {
			return inv, "USAGE"
		}
		value := ""
		if len(pos) > 0 {
			value = pos[0]
		}
		inv.Language = &value
		return inv, ""
	}
	if cmd == "start" {
		delete(flags, "--human")
		if len(pos) != 1 || len(flags) != 0 || !wire.ValidID(pos[0]) {
			return inv, "USAGE"
		}
		inv.Start = strings.ToLower(pos[0])
		return inv, ""
	}
	if cmd == "pilot" {
		if len(pos) != 0 {
			return inv, "USAGE"
		}
		delete(flags, "--human")
		p, code := parsePilot(flags)
		p.Human = inv.Human
		return p, code
	}
	if cmd == "serve" {
		inv.Store, inv.Endpoint = flags["--store"], flags["--endpoint"]
		if len(flags) != 2 || len(pos) != 0 || inv.Store == "" || inv.Endpoint == "" {
			return inv, "USAGE"
		}
		return inv, ""
	}

	delete(flags, "--human")
	if cmd == "rule" && len(pos) == 0 && len(flags) == 0 {
		inv.Contents = true
		inv.Request.Cmd = "rule"
		return inv, ""
	}
	if cmd == "rule" && o.Human && len(pos) > 0 && o.Catalog != nil && !strings.EqualFold(pos[0], "demo") && !strings.EqualFold(pos[0], "bge") {
		matches := o.Catalog.Names(pos[0], o.Lang, !o.Plain)
		ids := slices.Sorted(maps.Keys(matches))
		if len(ids) > 1 {
			var b page
			b.line("%s", o.line("RULE.choose_book"))
			for _, id := range ids {
				if o.Plain && !wire.ValidID(id) {
					continue
				}
				b.line("  %s  |  %s", matches[id], o.ruleLink("bge rule "+id))
			}
			inv.Help = b.String()
			return inv, ""
		}
		if len(ids) == 1 {
			pos[0] = ids[0]
		}
	}
	if cmd == "rule" && o.Human && len(pos) > 2 && len(flags) == 0 {
		pos = []string{pos[0], strings.Join(pos[1:], " ")}
	}
	if cmd == "rule" && len(pos) == 1 && len(flags) == 0 && wire.ValidID(pos[0]) {
		inv.Contents = true
		inv.Request = wire.Request{Cmd: "rule", Game: pos[0]}
		return inv, ""
	}
	if cmd == "explain" {
		if len(flags) != 0 || len(pos) < 2 || len(pos) > 3 || !wire.ValidID(pos[0]) || pos[1] == "" {
			return inv, "USAGE"
		}
		inv.Request.Game = pos[0]
		inv.Explain = &Item{ID: pos[1]}
		if len(pos) == 3 {
			inv.Explain.Trigger = pos[2]
		}
		return inv, ""
	}
	var packet []byte
	if _, useStdin := flags["--json-stdin"]; useStdin {
		if len(flags) != 1 || len(pos) != 0 {
			return inv, "USAGE"
		}
		packet, ok = readPacket(stdin)
		// Files can be pretty-printed, but stdin is one JSON line. Count
		// surrounding whitespace toward the size limit before trimming.
		if bytes.ContainsAny(bytes.Trim(packet, " \t\r\n"), "\r\n") {
			return inv, "USAGE"
		}
	} else {
		packet, ok = fromFlags(cmd, flags, pos)
	}
	if !ok {
		return inv, "USAGE"
	}
	req, err := wire.DecodeRequest(packet)
	if err != nil {
		return inv, wire.ErrorCode(err)
	}
	if req.Cmd != cmd {
		return inv, "USAGE"
	}
	inv.Request = req
	return inv, ""
}

func parsePilot(flags map[string]string) (Invocation, string) {
	cfg := pilot.Config{Match: flags["-m"], Seat: flags["-s"], Count: 1}
	if !wire.ValidID(cfg.Match) || !wire.ValidID(cfg.Seat) {
		return Invocation{}, "USAGE"
	}
	for name, value := range flags {
		if name == "-m" || name == "-s" {
			continue
		}
		n, err := strconv.ParseInt(value, 10, strconv.IntSize)
		if err != nil || n < 0 || n > wire.MaxInt || strconv.FormatInt(n, 10) != value {
			return Invocation{}, "USAGE"
		}
		switch {
		case name == "--count" && n > 0:
			cfg.Count = int(n)
		case name == "--wait-ms" && n <= 60000:
			cfg.WaitMS = n
		default:
			return Invocation{}, "USAGE"
		}
	}
	return Invocation{Pilot: &cfg}, ""
}

// Flags may surround positional arguments. A value beginning with a dash
// must use --name=value so a missing value cannot swallow another flag.
func split(args []string) (map[string]string, []string, bool) {
	flags := make(map[string]string)
	var pos []string
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if !strings.HasPrefix(arg, "-") {
			pos = append(pos, arg)
			continue
		}
		name, val, attached := strings.Cut(arg, "=")
		if _, exists := flags[name]; exists {
			return nil, nil, false
		}
		switch name {
		case "--human", "--json-stdin", "--regex", "--expand-first", "--preview-first":
			if attached {
				return nil, nil, false
			}
		default:
			if !attached {
				if len(args) == 0 || strings.HasPrefix(args[0], "-") {
					return nil, nil, false
				}
				val, args = args[0], args[1:]
			}
			if !utf8.ValidString(val) {
				return nil, nil, false
			}
		}
		flags[name] = val
	}
	return flags, pos, true
}

func readPacket(r io.Reader) ([]byte, bool) {
	b, err := io.ReadAll(io.LimitReader(r, wire.MaxRequestBytes+1))
	return b, err == nil && len(b) <= wire.MaxRequestBytes
}

func fileValue(path string) (json.RawMessage, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	return readPacket(f)
}

// Keep explicit zero values, omissions and raw JSON distinct. DecodeRequest checks the
// complete field set for the chosen command, including table subcommands.
func fromFlags(cmd string, flags map[string]string, pos []string) ([]byte, bool) {
	m := map[string]any{"v": wire.Version, "cmd": cmd}
	switch cmd {
	case "rule":
		if len(pos) < 1 || len(pos) > 2 {
			return nil, false
		}
		m["game"] = pos[0]
		if len(pos) == 2 {
			m["ref"] = pos[1]
		}
	case "draft", "table":
		if len(pos) != 1 {
			return nil, false
		}
		if cmd == "table" {
			m["op"] = pos[0]
		} else if pos[0] != "add" && pos[0] != "remove" && pos[0] != "seal" {
			return nil, false
		}
	default:
		if len(pos) != 0 {
			return nil, false
		}
	}
	for flag, val := range flags {
		switch flag {
		case "-m":
			m["match"] = val
		case "-s":
			m["seat"] = val
		case "--command-id":
			m["commandId"] = val
		case "--basis", "--cursor", "--input", "--channel", "--window", "--text", "--grep":
			m[flag[2:]] = val
		case "--game", "--ref":
			if cmd == "rule" {
				return nil, false
			}
			m[flag[2:]] = val
		case "--event":
			m["eventId"] = json.Number(val)
		case "--to", "--after", "--limit", "--timeout":
			m[flag[2:]] = json.Number(val)
		case "--regex":
			m["regex"] = true
		case "--config", "--action", "--path", "--policy":
			if !fileAllowed(cmd, flag) {
				return nil, false
			}
			raw, ok := fileValue(val)
			if !ok {
				return nil, false
			}
			if cmd == "draft" {
				m["action"] = map[string]any{"kind": "draft." + pos[0], "path": raw}
			} else {
				m[flag[2:]] = raw
			}
		default:
			return nil, false
		}
	}
	packet, err := wire.Canonical(m)
	return packet, err == nil
}

func fileAllowed(cmd, flag string) bool {
	switch flag {
	case "--config":
		return cmd == "new"
	case "--action":
		return cmd == "preview" || cmd == "commit"
	case "--path":
		return cmd == "expand" || cmd == "draft"
	case "--policy":
		return cmd == "table"
	}
	return false
}
