// Package paired orchestrates one native runner per OS. Archive equality
// is a reference comparison. Launch and continuation authority are external.
package paired

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"bge.invalid/engine/game"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/play"
	"bge.invalid/engine/gate/run"
	"bge.invalid/engine/gate/trace"
	"bge.invalid/engine/gate/trace/scope"
	"bge.invalid/engine/wire"
)

const Version = "paired-v1"
const Policy = "gate-v1"
const rowLimit = 1000000

var refused = errors.New("paired: refused or incomplete")

func bytesOf(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
func hash(v any) string             { return bridge.Sum(bytesOf(v)) }
func nonce() string                 { var b [32]byte; rand.Read(b[:]); return fmt.Sprintf("%x", b) }
func number(n int) string           { return strconv.Itoa(n) }
func join(root, name string) string { return filepath.Join(root, name) }

type Seed struct {
	Setup int
	Seed  uint64
}

// Plan specifies the full rotation, independent of interruptions. Prefix is
// an exclusive barrier. A value equal to len(Seeds) allows one complete window.
type Plan struct {
	Version, Game, Policy            string
	WindowsWidth, LinuxWidth, Prefix int
	WindowsDelayMS                   int
	Seeds                            []Seed
	Checks                           []SetupCheck `json:",omitempty"`
}
type Native struct {
	OS, Arch, Go, Revision, Tags       string
	Binary, Worker, Executable, Runner string
	Catalog                            string
}
type Manifest struct {
	Job, Remote, Origin string
	Plan                Plan
	Scope               scope.Inventory
	Windows, Linux      Native
	Pins                game.Versions
	Setups              []string
	Trace               string
}

func identify(a gate.Adapter) (Native, error) {
	id, err := evidence.Self()
	if err != nil || !bridge.PinRE.MatchString(id.Source) || id.Tags != "bge_test" {
		return Native{}, refused
	}
	path, err := os.Executable()
	if err != nil {
		return Native{}, err
	}
	name := "gaterun"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	runner := join(filepath.Dir(path), name)
	f, err := a.Factory()
	if err != nil {
		return Native{}, err
	}
	catalog := hash([]any{f.Versions, a.Setups, a.Limits, a.Game.GateSchedule})
	n := Native{runtime.GOOS, runtime.GOARCH, runtime.Version(), id.Source, id.Tags, id.Binary, bridge.ArchiveHash(runner), path, runner, catalog}
	if !n.valid(runtime.GOOS) {
		return Native{}, refused
	}
	return n, nil
}
func (n Native) valid(side string) bool {
	return n.OS == side && n.Arch != "" && n.Go != "" && n.Tags == "bge_test" && bridge.PinRE.MatchString(n.Revision) &&
		bridge.HashRE.MatchString(n.Binary) && bridge.HashRE.MatchString(n.Worker) && bridge.HashRE.MatchString(n.Catalog) && n.Executable != "" && n.Runner != ""
}

func (m Manifest) validate() error {
	p, w, l := m.Plan, m.Windows, m.Linux
	if !bridge.HashRE.MatchString(m.Job) || !bridge.HashRE.MatchString(m.Remote) || m.Origin != "pair-"+m.Job[:24] ||
		!w.valid("windows") || !l.valid("linux") || w.Revision != l.Revision || w.Arch != l.Arch || w.Catalog != l.Catalog ||
		p.Version != Version || p.Policy != Policy || p.Game != m.Pins.Game || !wire.ValidID(p.Game) || len(m.Setups) == 0 ||
		p.WindowsWidth < 1 || p.WindowsWidth > 4 || p.LinuxWidth < 1 || p.LinuxWidth > 72 || p.WindowsDelayMS < 0 || p.WindowsDelayMS > 30000 ||
		p.Prefix < 1 || p.Prefix > len(p.Seeds) || len(p.Seeds) > 100000 {
		return refused
	}
	if len(p.Checks) != 0 && !m.validChecks() {
		return refused
	}
	seen := map[uint64]bool{}
	for _, s := range p.Seeds {
		if s.Setup < 0 || s.Setup >= len(m.Setups) || seen[s.Seed] {
			return refused
		}
		seen[s.Seed] = true
	}
	return nil
}

func (m Manifest) tracePlan() ([]byte, error) {
	if err := m.validate(); err != nil {
		return nil, err
	}
	p := m.Plan
	spec := trace.Spec{Mode: "smoke", Game: p.Game, GitCommit: m.Windows.Revision, GOARCH: m.Windows.Arch,
		SourceDigest: "sha256:" + hash(m.Windows.Revision), CandidateDigest: "sha256:" + m.Windows.Catalog, RulesDigest: "sha256:" + hash(m.Pins),
		PolicyVersion: p.Policy, PolicyDigest: "sha256:" + hash(p), PolicySeedDigest: "sha256:" + hash(p.Seeds), Endpoint: "terminal", MaxRows: rowLimit, RunID: m.Job}
	for _, s := range p.Seeds {
		cfg := m.Setups[s.Setup]
		var c wire.Config
		if json.Unmarshal([]byte(cfg), &c) != nil {
			return nil, refused
		}
		spec.Seeds = append(spec.Seeds, trace.Seed{SeedHex: fmt.Sprintf("%x", play.Seed(s.Seed)), ConfigDigest: "sha256:" + bridge.Sum([]byte(cfg)), Seats: c.Seats})
	}
	return trace.Build(spec, m.Scope)
}

func (m Manifest) schedule(n Native) run.Plan {
	width, delay := m.Plan.LinuxWidth, 0
	if n.OS == "windows" {
		width, delay = m.Plan.WindowsWidth, m.Plan.WindowsDelayMS
	}
	p := run.Plan{ID: hash(m), Inputs: []run.Input{{Path: n.Executable, SHA256: n.Binary}, {Path: n.Runner, SHA256: n.Worker}}}
	for i, s := range m.Plan.Seeds {
		argv := []string{n.Executable, "gate", "paired", "unit", m.Plan.Game, number(i), number(s.Setup), strconv.FormatUint(s.Seed, 10), number(delay), n.Catalog}
		if len(m.Plan.Checks) > 0 {
			argv = append(argv, hash(m.Plan.Checks[s.Setup]))
		}
		p.Units = append(p.Units, run.Unit{ID: number(i), Argv: argv, Env: []string{"GOMAXPROCS=" + number(width)}, Timeout: 5 * time.Minute})
	}
	return p
}

func mainPackage() (string, error) {
	b, ok := debug.ReadBuildInfo()
	if !ok || b.Path == "" || strings.Trim(b.Path, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._/-") != "" || strings.HasPrefix(b.Path, "-") {
		return "", refused
	}
	return b.Path, nil
}
