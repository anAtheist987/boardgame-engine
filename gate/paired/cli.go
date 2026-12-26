package paired

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/stream"
	"bge.invalid/engine/gate/trace/scope"
	"bge.invalid/engine/wire"
)

func decode(b []byte, v any, strict bool) bool {
	d := json.NewDecoder(bytes.NewReader(b))
	if strict {
		d.DisallowUnknownFields()
	}
	return bridge.UniqueFields(json.NewDecoder(bytes.NewReader(b))) && d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}

func readConfig(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil || !decode(raw, v, true) {
		return refused
	}
	return nil
}

// prepare checks the complete schedule and independent inventory before
// provisioning. Use a provisional peer with the same catalog until then.
func prepare(a gate.Adapter, p Plan, inv scope.Inventory, config string, n Native) (Manifest, []byte, error) {
	f, e := a.Factory()
	if e != nil || a.Game.ID != p.Game || !wire.ValidID(p.Game) {
		return Manifest{}, nil, refused
	}
	m := Manifest{Job: nonce(), Remote: config, Plan: p, Scope: inv, Windows: n, Pins: f.Versions}
	m.Origin = "pair-" + m.Job[:24]
	for i, setup := range a.Setups {
		if _, err := a.Creator(i); err != nil {
			return Manifest{}, nil, refused
		}
		b, err := wire.Canonical(setup)
		if err != nil {
			return Manifest{}, nil, refused
		}
		m.Setups = append(m.Setups, string(b))
	}
	m.Linux = n
	m.Linux.OS = "linux"
	raw, err := m.tracePlan()
	if err != nil {
		return Manifest{}, nil, err
	}
	m.Trace = bridge.Sum(raw)
	return m, raw, nil
}

func (c *controller) prepare(a gate.Adapter, p Plan, inv scope.Inventory, config string) error {
	n, err := identify(a)
	if err != nil {
		return fmt.Errorf("local identity: %w", err)
	}
	m, raw, err := prepare(a, p, inv, config, n)
	if err != nil {
		return err
	}
	m.Linux, err = c.remote.prepare(m)
	if err != nil {
		return fmt.Errorf("provisioning: %w", err)
	}
	if err = m.validate(); err != nil {
		return fmt.Errorf("peer identity: %w", err)
	}
	if bridge.WriteNew(join(c.root, "manifest"), bytesOf(m)) != nil || bridge.WriteNew(join(c.root, "plan.json"), raw) != nil {
		return refused
	}
	if err = c.remote.install(m); err != nil {
		return fmt.Errorf("install manifest: %w", err)
	}
	c.m = m
	return nil
}

// Only the two built-in exercises have a sample launcher. It cannot cross
// a configured prefix or authorize a title. A reviewed receipt is an explicit
// handoff for these exercises, never authentication of a reviewer.
type rehearsal struct{ reviewed string }

func (r rehearsal) Reserve(p Proposal) (Window, error) {
	plan := p.Manifest.Plan
	if len(plan.Checks) > 0 || plan.Game != "DEMO" && plan.Game != "TESTGAME" || p.Parent != r.reviewed || min(p.Windows, p.Linux) >= plan.Prefix {
		return Window{}, refused
	}
	return Window{p.Windows, p.Linux, plan.Prefix}, nil
}

// Run operates a Windows controller with a Linux peer. Supply an independent
// Authority for dispatch. A nil authority cannot start or resume work.
func Run(args []string, out io.Writer, catalog map[string]gate.Adapter, authority Authority) error {
	if len(args) >= 2 {
		switch args[0] {
		case "identity", "native", "unit":
			a, ok := catalog[args[1]]
			if !ok || a.Game.ID != args[1] {
				return refused
			}
			if args[0] == "unit" {
				if !filepath.IsAbs(os.Getenv("GATERUN_STOP")) {
					return refused
				}
				return unit(a, args[2:], out)
			}
			n, err := identify(a)
			if err != nil {
				return err
			}
			if args[0] == "identity" && len(args) == 2 {
				return json.NewEncoder(out).Encode(n)
			}
			if len(args) != 5 || runtime.GOOS != "linux" {
				return refused
			}
			var m Manifest
			if load("manifest", &m) != nil || m.validate() != nil || m.Plan.Game != a.Game.ID || n != m.Linux || hash(m) != args[2] || n.Executable != join(filepath.Dir(n.Runner), "bge") {
				return refused
			}
			if len(m.Plan.Checks) > 0 && (args[3] == "identity" || args[3] == "launch" || args[3] == "admit") {
				p, inv, e := CertificationPlan(a)
				if e != nil || !m.matches(a, p, inv) {
					return refused
				}
			}
			raw, err := base64.RawStdEncoding.DecodeString(args[4])
			if err != nil {
				return refused
			}
			if args[3] == "admit" {
				return admit(m, raw, out)
			}
			result, err := remoteNative(m, args[3], raw)
			if err != nil {
				return err
			}
			if s, ok := result.(string); ok {
				_, err = fmt.Fprintln(out, s)
				return err
			}
			return json.NewEncoder(out).Encode(result)
		}
	}
	fmt.Fprintln(out, "Reference only. A completed exercise does not establish release safety.")
	op := "start"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		op, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("paired", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	id := fs.String("game", "", "catalog ID")
	cfg := fs.String("remote", "", "remote configuration")
	plan := fs.String("plan", "", "ordered plan")
	inventory := fs.String("scope", "", "approved inventory")
	dir := fs.String("out", "", "private job")
	target := fs.String("side", "windows", "side to stop")
	review := fs.String("reviewed", "", "approved exercise receipt")
	if fs.Parse(args) != nil || fs.NArg() != 0 || *dir == "" || *cfg == "" || runtime.GOOS != "windows" || *review != "" && op != "resume" {
		return refused
	}
	root, err := filepath.Abs(*dir)
	if err != nil {
		return refused
	}
	remote, digest, err := site(*cfg)
	if err != nil {
		return err
	}
	c := controller{root: root, remote: remote}
	newJob := bridge.Absent(root)
	if newJob {
		if op != "prepare" && op != "start" || bridge.MakePrivate(root) != nil {
			return refused
		}
	} else if op == "prepare" || !bridge.Private(root) || *plan != "" || *inventory != "" {
		return refused
	}
	lock := join(root, "control")
	if os.Mkdir(lock, 0700) != nil {
		return refused
	}
	defer os.Remove(lock)
	if *id == "" && !newJob {
		var m Manifest
		if load(join(root, "manifest"), &m) != nil {
			return refused
		}
		*id = m.Plan.Game
	}
	a, ok := catalog[*id]
	if !ok || a.Game.ID != *id || len(a.Setups) == 0 {
		return refused
	}
	if newJob {
		p := Plan{Version: Version, Game: *id, Policy: Policy, WindowsWidth: 4, LinuxWidth: 4, Prefix: 21}
		for i := 0; i < p.Prefix; i++ {
			p.Seeds = append(p.Seeds, Seed{i % len(a.Setups), uint64(i)})
		}
		if *plan != "" {
			p = Plan{}
			if readConfig(*plan, &p) != nil {
				return refused
			}
		}
		var inv scope.Inventory
		if *inventory != "" {
			if readConfig(*inventory, &inv) != nil {
				return refused
			}
		} else if *id == "DEMO" || *id == "TESTGAME" {
			inv = scope.Inventory{{ID: *id, Modes: []string{"smoke"}}}
		} else {
			return refused
		}
		if len(p.Checks) > 0 {
			return refused
		}
		if err = c.prepare(a, p, inv, digest); err != nil {
			return err
		}
	}
	if err = c.open(a, digest); err != nil {
		return fmt.Errorf("reopen: %w", err)
	}
	if len(c.m.Plan.Checks) > 0 {
		return refused
	}
	switch op {
	case "prepare", "status":
		return c.status(out)
	case "start", "resume":
		if a, ok := authority.(rehearsal); ok {
			a.reviewed = *review
			authority = a
		}
		if err = c.launch(authority, op == "resume"); err != nil {
			return fmt.Errorf("dispatch: %w", err)
		}
		fmt.Fprintln(out, "submitted", hash(c.m))
	case "stop":
		if err = c.stop(*target); err != nil {
			return err
		}
		fmt.Fprintln(out, "acknowledged and closed", *target)
	case "fetch":
		return c.fetch(out)
	default:
		return refused
	}
	return nil
}

// CLI offers synthetic rehearsal only. Do not expose arbitrary private error
// text, paths, seeds, transport logs or process tokens in diagnostics.
func CLI(args []string, out io.Writer, catalog map[string]gate.Adapter) int {
	err := Run(args, out, catalog, rehearsal{})
	if err == nil {
		return 0
	}
	var mismatch stream.Failure
	if errors.As(err, &mismatch) {
		fmt.Fprintln(out, mismatch)
	} else if errors.Is(err, refused) {
		fmt.Fprintln(out, err)
	} else {
		fmt.Fprintln(out, refused)
	}
	return 2
}
