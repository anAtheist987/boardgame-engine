package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/conformance"
	"bge.invalid/engine/gate/evidence"
)

const defaultFastSeeds = 200
const maxSeeds = gate.MaxSeeds

func schedule(a gate.Adapter, count int) ([][]uint64, error) {
	return a.Schedule(count)
}

func oneSetup(a gate.Adapter, i int) gate.Adapter {
	a.Setups = a.Setups[i : i+1]
	a.Game.GateSetups = a.Setups
	if len(a.Game.GateSchedule) > 0 {
		a.Game.GateSchedule = a.Game.GateSchedule[i : i+1]
	}
	return a
}

func (c command) fast(a gate.Adapter, count int, dir, source string, out io.Writer) int {
	groups, err := schedule(a, count)
	if err != nil {
		fmt.Fprintln(out, err)
		return 2
	}
	id, err := evidence.Self()
	if err != nil || os.Mkdir(dir, 0700) != nil {
		fmt.Fprintln(out, "cannot start gates")
		return 2
	}
	if a.Limits.Decisions == 0 {
		a.Limits.Decisions = gate.MaxDecisions
	}
	if a.Limits.Breadth == 0 {
		a.Limits.Breadth = 1024
	}
	code := 0
	if source == "" {
		fmt.Fprintln(out, "state-imports not-checked (no --source)")
	} else if err := conformance.StateImports(source); err != nil {
		fmt.Fprintln(out, "state-imports fail", err)
		code = 1
	} else {
		fmt.Fprintln(out, "state-imports pass")
	}
	for i, seeds := range groups {
		if len(seeds) == 0 {
			continue
		}
		one := oneSetup(a, i)
		root := dir
		if len(groups) > 1 {
			root = filepath.Join(dir, fmt.Sprintf("setup-%d", i))
			if os.Mkdir(root, 0700) != nil {
				return 2
			}
		}
		for _, kind := range []string{"conformance", "invariants", "privacy"} {
			path := filepath.Join(root, kind)
			pin := c.trust(id)
			pin.Plan, err = c.launchSeeds(one, kind, "", seeds, path)
			if err != nil {
				reportFastFailure(out, kind, i, path)
				code = 2
				continue
			}
			reportFastEvidence(out, kind, path, pin.Plan)
			v, err := reportVerdict(out, kind, path, pin)
			if err != nil {
				code = 2
				continue
			}
			// Only the known public example has a reviewed empty inventory.
			// An unmarked registration must not turn fast green.
			if v.Status != "pass" && !(kind == "privacy" && a.Game.ID == "DEMO" && v.Status == "not-applicable") {
				code = max(code, 1)
			}
		}
	}
	return code
}

// Keep printable paths verbatim for existing readers. A control character
// must never turn a directory name into another evidence or plan line.
func fastDirectory(label, path string) string {
	if !utf8.ValidString(path) || strings.IndexFunc(path, func(r rune) bool { return !unicode.IsGraphic(r) }) >= 0 {
		return "escaped " + label + " " + strconv.Quote(path)
	}
	return label + " " + path
}

func reportFastFailure(out io.Writer, kind string, setup int, path string) {
	fmt.Fprintf(out, "%s capture failed\nattempted setup-%d %s\n", kind, setup, fastDirectory("path", path))
}

func reportFastEvidence(out io.Writer, kind, path, plan string) {
	fmt.Fprintf(out, "%s %s\nplan %s\n", kind, fastDirectory("evidence", path), plan)
}
