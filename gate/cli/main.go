// Package cli runs the single-platform gate command on a composed catalog.
package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"bge.invalid/engine/game"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/conformance"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/invariants"
	"bge.invalid/engine/gate/judge"
	"bge.invalid/engine/gate/paired"
	"bge.invalid/engine/gate/privacy"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/wire"
)

// The compatibility command alone supplies synthetic providers and controls.
type fixtures struct {
	flags      func(*flag.FlagSet) *string
	allowed    func(string, string) bool
	partitions func(string) []evidence.Partition
	wrap       func(*gate.Adapter, evidence.Plan, *[]evidence.Row)
}

type command struct {
	titles   map[string]gate.Adapter
	pins     map[string]game.Versions
	fixtures *fixtures
}

func compose(root string, games []plugin.Game) (command, error) {
	c := command{titles: make(map[string]gate.Adapter), pins: make(map[string]game.Versions)}
	fs, _, err := plugin.Resolve(root, games...)
	if err != nil {
		return command{}, err
	}
	for _, f := range fs {
		for _, g := range games {
			if g.ID != f.Versions.Game || len(g.GateSetups) == 0 || f.Open == nil {
				continue
			}
			// Never reuse a tested provider on a fresh fold. Recheck the
			// registration pins on each load against the admitted catalog.
			load := g.Load
			g.Load = func(root string) (game.Factory, error) {
				next, err := load(root)
				if err != nil || next.Versions != f.Versions || next.Privacy != f.Privacy {
					return game.Factory{}, errors.New("gate: registration changed")
				}
				return next, nil
			}
			limits := g.GateLimits
			if limits.Decisions < 0 || limits.Breadth < 0 || limits.FastSeeds < 0 || limits.FastSeeds > maxSeeds {
				return command{}, errors.New("gate: invalid limits")
			}
			limits.Decisions = min(limits.Decisions, gate.MaxDecisions)
			c.titles[g.ID] = gate.Adapter{Game: g, Root: root, Setups: g.GateSetups, Limits: limits}
			c.pins[g.ID] = f.Versions
		}
	}
	return c, nil
}

// Run handles bge gate. Only registrations supplied by the composer are used.
func Run(args []string, out io.Writer, root string, games ...plugin.Game) int {
	if len(args) > 0 && (args[0] == "paired" || args[0] == "certify") {
		games = pairedCatalog(games)
	}
	c, err := compose(root, games)
	if err != nil {
		fmt.Fprintln(out, "invalid gate catalog")
		return 2
	}
	return c.run(args, out, out)
}

func (c command) run(args []string, out, diagnostics io.Writer) int {
	if len(args) > 0 && args[0] == "certify" && c.fixtures == nil {
		return paired.Certify(args[1:], out, c.titles, nil)
	}
	if len(args) > 0 && args[0] == "paired" {
		return paired.CLI(args[1:], out, c.titles)
	}
	if len(args) == 2 && args[0] == "crash-child" {
		a, ok := c.titles[args[1]]
		if ok {
			child(a)
		}
		return 2
	}
	if len(args) == 2 && args[0] == "judge" {
		id, err := evidence.Self()
		if err != nil {
			return 2
		}
		v, err := judge.Verify(args[1], c.trust(id))
		if err != nil {
			fmt.Fprintln(diagnostics, err)
			return 2
		}
		if json.NewEncoder(out).Encode(v) != nil {
			return 2
		}
		if v.Status != "pass" {
			return 1
		}
		return 0
	}
	fast := c.fixtures == nil && len(args) > 0 && args[0] == "fast"
	if len(args) == 0 || !fast && args[0] != "conformance" && args[0] != "invariants" && args[0] != "privacy" {
		if c.fixtures == nil {
			fmt.Fprintln(diagnostics, "bge gate conformance|invariants|privacy|fast --game ID [--seeds N] [--out NEW_DIR]\nbge gate fast also accepts --source DIR\nbge gate certify --game ID --peer CONFIG --out JOB\nbge gate judge DIR")
		} else {
			fmt.Fprintln(diagnostics, "bgegate conformance|invariants|privacy --game ID [--seeds N] [--out NEW_DIR]\nbgegate judge DIR")
		}
		return 2
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(diagnostics)
	title := fs.String("game", "", "registered title")
	count := 1
	var source string
	if fast {
		fs.StringVar(&source, "source", "", "state and reducer source directory")
		fs.IntVar(&count, "seeds", defaultFastSeeds, "total games per gate (adapter may override default)")
	} else {
		fs.IntVar(&count, "seeds", 1, "seeds per configuration")
	}
	dir := fs.String("out", "", "new evidence directory (default in system temp)")
	variant := new(string)
	if c.fixtures != nil {
		variant = c.fixtures.flags(fs)
	}
	if fs.Parse(args[1:]) != nil {
		return 2
	}
	const minSeeds = 1
	program := "bge gate"
	if c.fixtures != nil {
		program = "bgegate"
	}
	// Only the subcommands listed above can reach this flag set.
	help := program + " " + fs.Name() + " --help"
	if fs.NArg() != 0 {
		fmt.Fprintln(diagnostics, "unexpected trailing arguments. Remove them and use flags such as --game ID. See", help)
		return 2
	}
	if count < minSeeds || count > maxSeeds {
		unit := "seeds per setup"
		if fast {
			unit = "total games per gate across setups"
		}
		fmt.Fprintf(diagnostics, "use --seeds N with %d to %d %s. See %s\n", minSeeds, maxSeeds, unit, help)
		return 2
	}
	if *title == "" {
		fmt.Fprintln(diagnostics, "missing game. Use --game ID with a registered title. See", help)
		return 2
	}
	id := *title
	a, ok := c.titles[id]
	if !ok || c.fixtures != nil && !c.fixtures.allowed(id, *variant) {
		fmt.Fprintln(diagnostics, "unregistered title or variant")
		return 2
	}
	if *dir == "" {
		// Wire IDs may contain a colon, which is not a portable filename.
		*dir = filepath.Join(os.TempDir(), fmt.Sprintf("gate-%s-%s-%d", strings.ReplaceAll(id, ":", "_"), args[0], time.Now().UnixNano()))
	}
	if fast {
		explicit := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "seeds" {
				explicit = true
			}
		})
		if !explicit && a.Limits.FastSeeds > 0 {
			count = a.Limits.FastSeeds
		}
		return c.fast(a, count, *dir, source, out)
	}
	if args[0] == "privacy" && privacy.Registered(a) && len(a.Setups) > 1 {
		// Gate-v1 has one inventory per bundle. Keep that format and
		// isolate the roster-specific evidence just as fast does.
		if os.Mkdir(*dir, 0700) != nil {
			return 2
		}
		for i := range a.Setups {
			if _, err := a.Creator(i); err != nil {
				return 2
			}
			path := filepath.Join(*dir, fmt.Sprintf("setup-%d", i))
			if code := c.single(oneSetup(a, i), args[0], *variant, count, path, out, diagnostics); code != 0 {
				return code
			}
		}
		return 0
	}
	return c.single(a, args[0], *variant, count, *dir, out, diagnostics)
}

func (c command) single(a gate.Adapter, kind, variant string, count int, dir string, out, diagnostics io.Writer) int {
	p, err := c.launch(a, kind, variant, count, dir)
	if err != nil {
		fmt.Fprintln(diagnostics, "capture failed")
		return 2
	}
	fmt.Fprintf(out, "evidence %s\nplan %s\n", dir, p)
	if kind == "privacy" {
		// Preserve the capture exit contract. Print the same locally
		// verified result as fast, including for an unmarked provider.
		self, err := evidence.Self()
		if err != nil {
			return 2
		}
		pin := c.trust(self)
		pin.Plan = p
		if _, err := reportVerdict(out, kind, dir, pin); err != nil {
			return 2
		}
	} else if c.fixtures == nil {
		reportHooks(out, kind)
	}
	return 0
}

func reportVerdict(out io.Writer, kind, path string, pin judge.Trust) (judge.Verdict, error) {
	v, err := judge.Verify(path, pin)
	if err == nil {
		err = json.NewEncoder(out).Encode(v)
	}
	if err != nil {
		fmt.Fprintln(out, kind, "judge refused")
		return v, err
	}
	if kind == "privacy" {
		fmt.Fprintln(out, kind, v.Status)
	} else {
		reportHooks(out, kind)
	}
	return v, nil
}

func (c command) trust(id evidence.Identity) judge.Trust {
	pin := judge.Trust{Binary: id.Binary, Source: id.Source, Platform: id.Platform, Tags: id.Tags, Games: c.pins, Partitions: make(map[string][]judge.Partition)}
	if c.fixtures != nil {
		for name := range c.pins {
			for _, part := range c.fixtures.partitions(name) {
				pin.Partitions[name] = append(pin.Partitions[name], judge.Partition(part))
			}
		}
	}
	if c.fixtures == nil {
		pin.SetupPartitions = func(name, cfg string) ([]judge.Partition, bool) {
			a := c.titles[name]
			if !privacy.Registered(a) {
				return nil, false
			}
			for i, setup := range a.Setups {
				raw, err := wire.Canonical(setup)
				if err != nil || string(raw) != cfg {
					continue
				}
				_, parts, err := privacy.Bind(a, i)
				if err != nil {
					break
				}
				var result []judge.Partition
				for _, part := range parts {
					result = append(result, judge.Partition(part))
				}
				return result, true
			}
			return nil, true
		}
	}
	return pin
}

func (c command) launch(a gate.Adapter, kind, variant string, count int, dir string) (string, error) {
	seeds := make([]uint64, count)
	for i := range seeds {
		seeds[i] = uint64(i)
	}
	return c.launchSeeds(a, kind, variant, seeds, dir)
}

func (c command) launchSeeds(a gate.Adapter, kind, variant string, seeds []uint64, dir string) (string, error) {
	producer, err := evidence.Self()
	if err != nil {
		return "", err
	}
	p := evidence.Plan{Format: "gate-v1", Producer: producer, Gate: kind, Pins: c.pins[a.Game.ID], Limits: [2]int{a.Limits.Decisions, a.Limits.Breadth}, Variant: variant}
	if kind == "privacy" && c.fixtures != nil {
		p.Partitions = c.fixtures.partitions(p.Pins.Game)
	} else if kind == "privacy" && privacy.Registered(a) {
		if len(a.Setups) != 1 {
			return "", errors.New("privacy: expected one setup")
		}
		a, p.Partitions, err = privacy.Bind(a, 0)
		if err != nil {
			return "", err
		}
	}
	for i, c := range a.Setups {
		creator, e := a.Creator(i)
		if e != nil {
			return "", e
		}
		raw, e := wire.Canonical(c)
		if e != nil {
			return "", e
		}
		p.Configs = append(p.Configs, string(raw))
		tape := "seeded"
		if a.Script != nil {
			if t := a.Script(i); t != nil {
				// A fixed tape supplies its own new request, as in play.Run.
				if len(t) > 0 && slices.Contains(c.Seats, t[0].Seat) {
					creator = t[0].Seat
				}
				b, e := json.Marshal(t)
				if e != nil {
					return "", e
				}
				tape = evidence.Hash(b)
			}
		}
		p.Tapes = append(p.Tapes, tape)
		if creator != c.Seats[0] {
			if p.Creators == nil {
				p.Creators = make(map[int]string)
			}
			p.Creators[i] = creator
		}
	}
	p.Seeds = seeds
	w, err := evidence.Start(dir, p)
	if err != nil {
		return "", err
	}
	for _, n := range p.Seeds {
		for i := range a.Setups {
			u := c.capture(a, p, i, n)
			if err = w.Append(u); err != nil {
				return "", err
			}
		}
	}
	if w.Seal() != nil {
		return "", errors.New("seal")
	}
	return w.PlanHash(), nil
}
func (c command) capture(a gate.Adapter, p evidence.Plan, i int, n uint64) (u evidence.Unit) {
	defer func() {
		if recover() != nil {
			u = evidence.Unit{Reason: "panic"}
		}
	}()
	var codec []evidence.Row
	if c.fixtures != nil {
		c.fixtures.wrap(&a, p, &codec)
	}
	switch p.Gate {
	case "privacy":
		return private(a, p, i, n)
	case "invariants":
		if c.fixtures == nil {
			u = invariants.CaptureCommand(a, i, n, "gate")
		} else {
			u = invariants.Capture(a, i, n)
		}
	default:
		u, _ = conformance.Capture(a, i, n)
	}
	u.Rows = append(codec, u.Rows...)
	return u
}
