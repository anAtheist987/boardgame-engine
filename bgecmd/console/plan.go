package console

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"bge.invalid/engine/host"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/seat/launcher"
	authority "bge.invalid/engine/unstable/host"
	"bge.invalid/engine/wire"
)

type plan struct {
	lang    string
	store   string
	ttl     time.Duration
	create  wire.Request
	roles   map[string]host.Role
	harness launcher.Harness
	factory exec.Factory
	books   []string
}

func validPath(path string) bool {
	return path != "" && utf8.ValidString(path) && strings.IndexFunc(path, unicode.IsControl) < 0
}

func executable(path string) bool {
	if !validPath(path) || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Ext(path), ".exe")
	}
	return info.Mode().Perm()&0111 != 0
}

func (p *plan) parse(args []string, exe string, games ...plugin.Game) string {
	if len(args)%2 != 0 {
		return "USAGE"
	}
	p.roles = make(map[string]host.Role)
	flags := make(map[string]string)
	var first string
	agents := false
	for i := 0; i < len(args); i += 2 {
		key, val := args[i], args[i+1]
		if val == "" {
			return "USAGE"
		}
		switch key {
		case "--human", "--agent":
			if !wire.ValidID(val) || p.roles[val] != "" {
				return "USAGE"
			}
			if first == "" {
				first = val
			}
			if key == "--agent" {
				p.roles[val] = host.Delegate
				agents = true
			} else {
				p.roles[val] = host.Principal
			}
		case "--store", "-m", "--game", "--config", "--ttl", "--launcher":
			if flags[key] != "" {
				return "USAGE"
			}
			flags[key] = val
		default:
			return "USAGE"
		}
	}
	match, game := flags["-m"], flags["--game"]
	p.store = flags["--store"]
	if first == "" || !wire.ValidID(match) || !wire.ValidID(game) ||
		!validPath(p.store) || agents != (flags["--launcher"] != "") {
		return "USAGE"
	}
	if flags["--config"] == "" && (game != "DEMO" || len(p.roles) != 1) {
		return "USAGE"
	}
	p.ttl = 8 * time.Hour
	if value := flags["--ttl"]; value != "" {
		d, err := time.ParseDuration(value)
		if err != nil || d <= 0 {
			return "USAGE"
		}
		p.ttl = d
	}
	if !literalPath(exe) || !literalPath(os.TempDir()) || !executable(exe) {
		return "INTERNAL"
	}
	p.harness = launcher.Harness{Executable: flags["--launcher"], BGE: exe}
	if agents {
		name := "bge"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if !executable(p.harness.Executable) || filepath.Base(exe) != name ||
			strings.ContainsRune(filepath.Dir(exe), os.PathListSeparator) {
			return "USAGE"
		}
	}
	req, ok := creation(flags["--config"], match, game, first)
	if !ok || len(req.Config.Seats) != len(p.roles) {
		return "USAGE"
	}
	for _, seat := range req.Config.Seats {
		if p.roles[seat] == "" {
			return "USAGE"
		}
	}
	p.create = req
	cfg, err := authority.GameConfig(games...)
	if err != nil {
		return "INTERNAL"
	}
	p.books = cfg.Books
	for _, f := range cfg.Factories {
		if f.Versions.Game == game {
			return p.validate(f)
		}
	}
	return "UNSUPPORTED"
}

// Decode the file as a single value before embedding it. DecodeRequest then
// enforces the closed v1 config, unique seats, exact field types and packet cap.
func creation(path, match, game, seat string) (wire.Request, bool) {
	config := []byte(fmt.Sprintf(`{"scenario":"single","seats":[%q],"variants":{}}`, seat))
	if path != "" {
		var ok bool
		config, ok = readConfig(path)
		if !ok {
			return wire.Request{}, false
		}
	}
	packet := fmt.Sprintf(`{"v":1,"cmd":"new","commandId":%q,"match":%q,"game":%q,"seat":%q,"config":%s}`,
		rand.Text(), match, game, seat, config)
	req, err := wire.DecodeRequest([]byte(packet))
	return req, err == nil
}

func readConfig(path string) ([]byte, bool) {
	if !validPath(path) {
		return nil, false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > wire.MaxRequestBytes {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, wire.MaxRequestBytes+1))
	if err != nil || len(raw) > wire.MaxRequestBytes {
		return nil, false
	}
	config, err := wire.CanonicalJSON(raw)
	return config, err == nil
}

func (p *plan) validate(f exec.Factory) string {
	r := p.create
	// Ask the installed provider to validate setup in memory. Never publish
	// this candidate. The authority supplies its own entropy for real creation.
	probe, err := f.Open(r.Match, *r.Config, [32]byte{})
	if err != nil {
		return "USAGE"
	}
	if result := probe.Prepare(r, nil).Result; !result.OK {
		return "USAGE"
	}

	// Limit this host to the requested title and exact config. Recovery
	// reopens through this factory under lock, including checkpoint restores.
	// A valid view for one seat alone would not prove the full seating order.
	open := f.Open
	f.Open = func(match string, config wire.Config, seed [32]byte) (exec.Engine, error) {
		if match != r.Match || !reflect.DeepEqual(config, *r.Config) {
			return nil, errors.New("operator configuration mismatch")
		}
		return open(match, config, seed)
	}
	p.factory = f
	return ""
}
