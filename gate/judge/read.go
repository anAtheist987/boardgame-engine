// Package judge owns an independent gate-v1 reader and reference verdict.
// It never loads a title, executes a binary or asks a launcher for a result.
package judge

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"bge.invalid/engine/game"
	"bge.invalid/engine/wire"
)

// Trust comes from the reviewer, never a file in the evidence directory.
// Pin Plan for independent review. Local smoke can instead pin the entire
// producer identity and registration inventory from the reviewing build.
type Trust struct {
	Binary, Tags, Source, Platform, Plan string
	Games                                map[string]game.Versions
	// A local reviewer can supply the marked inventory independently
	// of the bundle. External review pins this information in Plan.
	Partitions      map[string][]Partition
	SetupPartitions func(game, config string) ([]Partition, bool)
}

type Partition struct{ Owner, Label, Token string }
type Verdict struct {
	Status, Category string
	Units            int
	Coverage         map[string]int
	Missing          []string
}
type plan struct {
	Format, Gate, Variant string
	Producer              struct{ Binary, Tags, Source, Platform string }
	Pins                  game.Versions
	Configs, Tapes        []string
	Seeds                 []uint64
	Limits                [2]int
	Partitions            []Partition
	Creators              map[int]string `json:",omitempty"`
	// Set only by CheckDisclosureWalk, never by a gate-v1 file.
	review      bool
	disclosures []string
}
type meta struct {
	Plan, Previous, Binary string
	Index, Setup           int
	Seed                   uint64
	Reason                 string
	Decisions              int
	Coverage               map[string]int
}
type checkpoint struct {
	Plan, Binary string
	Count        int
	Tail         string
}
type row struct {
	Kind              string
	Request, Reply    string `json:",omitempty"`
	Exit              int    `json:",omitempty"`
	Seq               int64  `json:",omitempty"`
	Seat, Label, A, B string `json:",omitempty"`
	Draws             int    `json:",omitempty"`
}

func hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func compact(v any) []byte { b, _ := json.Marshal(v); return b }
func exact(b []byte, dst any) bool {
	return json.Unmarshal(b, dst) == nil && bytes.Equal(compact(dst), b)
}
func read(path string) []byte {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return b
}
func framed(b []byte) []byte {
	h, body, ok := bytes.Cut(b, []byte("\n"))
	if !ok || hash(body) != string(h) || !bytes.HasSuffix(body, []byte("\n")) {
		return nil
	}
	return body
}
func tagged(tags string) bool {
	return slices.Contains(strings.FieldsFunc(tags, func(r rune) bool { return r == ',' || r == ' ' }), "bge_test")
}
func digest(h string) bool {
	b, err := hex.DecodeString(h)
	return err == nil && len(b) == 32 && strings.ToLower(h) == h
}
func (p plan) valid(t Trust, h string) bool {
	id := p.Producer
	if p.Format != "gate-v1" || !slices.Contains([]string{"privacy", "invariants", "conformance"}, p.Gate) || len(p.Seeds) == 0 || len(p.Configs) == 0 || len(p.Configs) != len(p.Tapes) || id.Binary != t.Binary || !digest(id.Binary) || id.Tags != t.Tags || id.Platform == "" || id.Source == "" {
		return false
	}
	if t.Plan != "" && h != t.Plan || t.Plan == "" && (t.Games == nil || id.Source != t.Source || id.Platform != t.Platform) {
		return false
	}
	if t.Games != nil && t.Games[p.Pins.Game] != p.Pins {
		return false
	}
	if p.Gate == "privacy" {
		var parts []Partition
		var registered bool
		if t.SetupPartitions != nil {
			parts, registered = t.SetupPartitions(p.Pins.Game, p.Configs[0])
		}
		if registered {
			if len(p.Configs) != 1 || len(p.Partitions) == 0 || !slices.Equal(parts, p.Partitions) {
				return false
			}
		} else if t.Partitions != nil && !slices.Equal(t.Partitions[p.Pins.Game], p.Partitions) {
			return false
		}
	}
	pins := p.Pins
	if !wire.ValidID(pins.Game) || pins.Config != "" {
		return false
	}
	pins.Config = "match"
	if !pins.Matches(pins) {
		return false
	}
	seen := map[uint64]bool{}
	for _, s := range p.Seeds {
		if seen[s] {
			return false
		}
		seen[s] = true
	}
	for i, creator := range p.Creators {
		if i < 0 || i >= len(p.Configs) || !wire.ValidID(creator) {
			return false
		}
		var cfg wire.Config
		if json.Unmarshal([]byte(p.Configs[i]), &cfg) != nil || !slices.Contains(cfg.Seats, creator) || creator == cfg.Seats[0] {
			return false
		}
	}
	for i, c := range p.Configs {
		b, err := wire.CanonicalJSON([]byte(c))
		if err != nil || string(b) != c || p.Tapes[i] != "seeded" && !digest(p.Tapes[i]) {
			return false
		}
	}
	for i, k := range p.Partitions {
		if !tagged(id.Tags) || p.Gate != "privacy" || !wire.ValidID(k.Owner) || !wire.ValidID(k.Label) || k.Token == "" {
			return false
		}
		for _, prior := range p.Partitions[:i] {
			if prior.Label == k.Label || prior.Token == k.Token {
				return false
			}
		}
	}
	return true
}

var corrupt = errors.New("refused: invalid evidence or trust binding")

func Verify(dir string, t Trust) (out Verdict, err error) {
	defer func() {
		if recover() != nil {
			out = Verdict{}
			err = corrupt
		}
	}()
	files, e := os.ReadDir(dir)
	if e != nil || len(files) != 4 {
		return Verdict{}, corrupt
	}
	b := read(filepath.Join(dir, "plan.json"))
	h := hash(b)
	var p plan
	if !bytes.HasSuffix(b, []byte("\n")) || !exact(b[:len(b)-1], &p) || string(read(filepath.Join(dir, "plan.sha256"))) != h || !p.valid(t, h) {
		return Verdict{}, corrupt
	}
	root := filepath.Join(dir, "units")
	fi, e := os.Lstat(root)
	if e != nil || !fi.IsDir() {
		return Verdict{}, corrupt
	}
	units, e := os.ReadDir(root)
	if e != nil || len(units) != len(p.Seeds)*len(p.Configs) {
		return Verdict{}, corrupt
	}
	end := checkpoint{Plan: h, Binary: t.Binary}
	end.Tail = hash(compact(end))
	out = Verdict{Status: "pass", Coverage: map[string]int{}}
	for i := range units {
		body := framed(read(filepath.Join(root, fmt.Sprintf("%08d.unit", i))))
		if body == nil {
			return Verdict{}, corrupt
		}
		lines := bytes.Split(body[:len(body)-1], []byte("\n"))
		var m meta
		if !exact(lines[0], &m) || m.Plan != h || m.Binary != t.Binary || m.Index != i || m.Setup != i%len(p.Configs) || m.Seed != p.Seeds[i/len(p.Configs)] || m.Previous != end.Tail {
			return Verdict{}, corrupt
		}
		rows := make([]row, len(lines)-1)
		for j, b := range lines[1:] {
			if !exact(b, &rows[j]) {
				return Verdict{}, corrupt
			}
			switch rows[j].Kind {
			case "encode":
				out.Coverage["raw-codec"]++
			case "crash", "world", "pair", "witness", "settle", "replay", "restore":
				out.Coverage[rows[j].Kind]++
			}
		}
		end.Count++
		end.Tail = hash(body)
		out.Units++
		for k, v := range m.Coverage {
			if v < 0 {
				return Verdict{}, corrupt
			}
			out.Coverage[k] += v
		}
		status, why := evaluate(p, m, rows)
		if status == "fail" && out.Status != "fail" || out.Status == "pass" && status != "pass" {
			out.Status = status
			out.Category = why
		}
	}
	if !bytes.Equal(framed(read(filepath.Join(dir, "checkpoint"))), append(compact(end), '\n')) {
		return Verdict{}, corrupt
	}
	for _, key := range []string{"join.ordered", "join.any", "join.all", "slot.enum", "slot.int", "slot.subset", "slot.space", "slot.entity", "node.paged", "stop.other-seat", "stop.random", "stop.hidden", "control.undo", "kind.draft.add", "kind.draft.remove", "kind.draft.seal", "exit.4"} {
		if out.Coverage[key] == 0 {
			out.Missing = append(out.Missing, key)
		}
	}
	if p.Gate == "conformance" || p.Gate == "invariants" {
		if out.Coverage["raw-codec"] == 0 {
			out.Missing = append(out.Missing, "raw-codec")
		}
	}
	return out, nil
}
