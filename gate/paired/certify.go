package paired

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/evidence"
	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
	"bge.invalid/engine/gate/trace/scope"
	"bge.invalid/engine/wire"
)

const usage = "bge gate certify [prepare|start|status|stop|fetch|resume|judge] --game ID --peer CONFIG --out JOB [--side windows|linux]"

// Certify uses the existing private paired controller. Only an independently
// accepted final comparison returns zero. A successful intermediate operation
// returns one with the next action, and a refused operation returns two.
func Certify(args []string, out io.Writer, catalog map[string]gate.Adapter, reviewer Reviewer) int {
	fail := func(next any) int {
		fmt.Fprintln(out, "certify blocked. Next step:", next)
		return 2
	}
	op := "prepare"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		op, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("certify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	id := fs.String("game", "", "")
	peer := fs.String("peer", "", "")
	dir := fs.String("out", "", "")
	target := fs.String("side", "", "")
	if fs.Parse(args) != nil || fs.NArg() != 0 || *id == "" || !slices.Contains([]string{"prepare", "start", "resume", "status", "stop", "fetch", "judge"}, op) || (*target != "" && op != "stop") || (op == "stop" && *target != "windows" && *target != "linux") {
		return fail(usage)
	}
	a, ok := catalog[*id]
	if !ok || a.Game.ID != *id || len(a.Setups) == 0 {
		return fail("register the exact game ID, loader and terminating GateSetups in the catalog")
	}
	self, err := evidence.Self()
	if err != nil || self.Tags != "bge_test" {
		return fail("build the composed bge command with -trimpath -buildvcs=true -tags=bge_test")
	}
	plan, inv, err := CertificationPlan(a)
	if err != nil {
		return fail(err)
	}
	if *peer == "" || *dir == "" {
		return fail(fmt.Sprintf("run bge gate certify %s --game %s --peer CONFIG --out JOB on Windows for the 10000-game pair", op, *id))
	}
	if runtime.GOOS != "windows" {
		return fail("run the tagged controller on Windows with the reviewed Linux peer configuration")
	}
	if !bridge.PinRE.MatchString(self.Source) {
		return fail("rebuild bge and gaterun from the clean committed integration checkout with -buildvcs=true")
	}
	root, err := filepath.Abs(*dir)
	if err != nil {
		return fail("use an absolute private job path")
	}
	if reviewer == nil && (op == "start" || op == "resume" || op == "judge") {
		reviewer, err = installedReviewer(root)
		if err != nil {
			return fail(err)
		}
	}
	remote, digest, err := site(*peer)
	if err != nil {
		return fail("provide a reviewed remote configuration with runsRoot and no inputsRoot via --peer")
	}
	c := controller{root: root, remote: remote}
	if op == "prepare" {
		if bridge.MakePrivate(root) != nil {
			return fail("choose a new job directory under a private parent via --out")
		}
	} else if !bridge.Private(root) {
		return fail("point --out at the original owner-only prepared job")
	}
	lock := join(root, "control")
	if os.Mkdir(lock, 0700) != nil {
		return fail("check the existing controller and wait for its operation to close")
	}
	defer os.Remove(lock)
	if op == "prepare" {
		if c.prepare(a, plan, inv, digest) != nil {
			return fail("verify both clean tagged builds and the sibling gaterun and bgeremote executables before preparing a new job")
		}
	}
	if c.open(a, digest) != nil || !c.m.matches(a, plan, inv) {
		return fail("have the independent reviewer reconcile the original manifest, peer identity and closed history")
	}
	next, err := c.certifyStep(op, *target, reviewer, out)
	if err != nil {
		return fail(err)
	}
	if next != "" {
		fmt.Fprintln(out, "certify pending. Next step:", next)
		return 1
	}
	fmt.Fprintln(out, "certify pass", *id, CertifyCount, "per OS", c.parent)
	return 0
}

// Recompute every configured input on reopen. A consistent rewrite of the
// manifest plus its hashes still needs the reviewer's independent freeze.
func (m Manifest) matches(a gate.Adapter, p Plan, inv scope.Inventory) bool {
	f, err := a.Factory()
	if err != nil || m.Pins != f.Versions || hash(m.Plan) != hash(p) || hash(m.Scope) != hash(inv) || len(m.Setups) != len(a.Setups) {
		return false
	}
	for i, setup := range a.Setups {
		b, e := wire.Canonical(setup)
		if e != nil || string(b) != m.Setups[i] {
			return false
		}
	}
	return true
}

func (c *controller) certifyStep(op, target string, reviewer Reviewer, out io.Writer) (string, error) {
	switch op {
	case "prepare":
		fmt.Fprintln(out, "prepared", hash(c.m))
		return "give the independent reviewer the frozen manifest and plan before running certify start with the same flags", nil
	case "start", "resume":
		if reviewer == nil {
			return "", errReviewer
		}
		if c.launch(reviewer, op == "resume") != nil {
			return "", errReservation
		}
		return "run certify status with the same flags to check the two workers", nil
	case "stop":
		if c.stop(target) != nil {
			return "", errors.New("verify worker shutdown and stop acknowledgement with the reviewer")
		}
		return "run certify status with the same flags to verify closure", nil
	case "status":
		progress := io.Discard
		if c.dispatch.Proposal.Attempt != "" {
			progress = out
		}
		if c.status(progress) != nil {
			return "", errors.New("ask the reviewer to check native worker identities and closure")
		}
		if c.dispatch.Proposal.Attempt != "" {
			return "run certify fetch with the same flags once both workers are closed", nil
		}
		if c.parent == "" {
			return "have the reviewer pin the prepared manifest before certify start", nil
		}
	case "fetch":
		if c.fetch(io.Discard) != nil {
			return "", errors.New("check both closed workers and the interrupted transfer with the reviewer before retrying fetch")
		}
	case "judge":
		if !c.complete() {
			return "", errIncomplete
		}
		if c.verifyLast() != nil || c.report(io.Discard) != nil {
			return "", errors.New("inspect the unmatched native snapshots and paired streams with the reviewer")
		}
		r := Review{Manifest: c.m, Returns: c.returns, Receipt: c.parent}
		verdict, err := r.approve(reviewer)
		if err != nil {
			return "", err
		}
		path := join(c.root, "verdict")
		if bridge.Absent(path) && bridge.WriteNew(path, bytesOf(verdict)) != nil {
			return "", errors.New("verify private verdict storage")
		}
		var saved Verdict
		if load(path, &saved) != nil || hash(saved) != hash(verdict) {
			return "", errors.New("resolve the conflicting verdict with the independent reviewer")
		}
		return "", nil
	default:
		return "", refused
	}
	if c.complete() {
		return "run certify judge with the same flags for independent review and mutation checks", nil
	}
	return "have the reviewer verify both returned prefixes before running certify resume with the same flags", nil
}

func (c *controller) complete() bool {
	if !c.m.validChecks() || c.dispatch.Proposal.Attempt != "" || len(c.returns) < 2 || !matchingPrefix(c.w, c.l) {
		return false
	}
	last := c.returns[len(c.returns)-1]
	if hash(last) != c.parent || last.Manifest != hash(c.m) || last.Windows != c.w.last() || last.Linux != c.l.last() {
		return false
	}
	for _, s := range []side{c.w, c.l} {
		st := s.last().Native.State
		if !st.Closed || st.Status != run.Done || st.Completed != CertifyCount {
			return false
		}
	}
	return true
}
