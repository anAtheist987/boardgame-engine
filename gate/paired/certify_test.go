package paired

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
)

// The test executable doubles as a separately pinned reviewer process.
func testRelay(op, root string) int {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		return 1
	}
	if op == "reserve" {
		var p Proposal
		if !bridge.Canonical(raw, &p) || p.Manifest.Job != root {
			return 1
		}
		_, err = os.Stdout.Write(bytesOf(Window{p.Windows, p.Linux, barrier}))
	} else {
		var r Review
		if !bridge.Canonical(raw, &r) || r.Manifest.Job != root {
			return 1
		}
		v := Verdict{Manifest: hash(r.Manifest), Receipt: r.Receipt, Status: "pass", Mutations: []Mutation{{"control", true, true, hash(raw)}}}
		_, err = os.Stdout.Write(append(bytesOf(v), '\n'))
	}
	if err != nil {
		return 1
	}
	return 0
}

func TestPinnedRelay(t *testing.T) {
	exe, err := os.Executable()
	must(t, err)
	m := certManifest(t)
	r := relay{root: m.Job, exe: exe}
	old := reviewerSHA256
	defer func() { reviewerSHA256 = old }()
	reviewerSHA256 = nonce()
	q := Proposal{Manifest: m, Attempt: m.Job}
	_, err = authorize(q, r)
	deny(t, err)
	reviewerSHA256 = bridge.ArchiveHash(exe)
	_, err = authorize(q, r)
	must(t, err)
	review := Review{Manifest: m, Receipt: nonce()}
	_, err = review.approve(r)
	must(t, err)
	r.root = nonce()
	_, err = authorize(q, r)
	deny(t, err)
}

type fakeReviewer struct {
	grant
	verdict Verdict
	err     error
	calls   int
}

func (f *fakeReviewer) Review(r Review) (Verdict, error) {
	f.calls++
	return f.verdict, f.err
}

func TestMutationReview(t *testing.T) {
	r := Review{Manifest: Manifest{Plan: Plan{Game: "relay"}}, Receipt: nonce()}
	good := Verdict{Status: "pass", Manifest: hash(r.Manifest), Receipt: r.Receipt}
	for i := range 10 {
		good.Mutations = append(good.Mutations, Mutation{ID: number(i), Evidence: nonce(), Killed: i < 9, Privacy: i == 0})
	}
	_, err := r.approve(nil)
	deny(t, err)
	_, err = r.approve(&fakeReviewer{verdict: good})
	must(t, err)
	for _, fault := range []string{"authority failed", "partial", "manifest", "receipt", "no evidence", "duplicate id", "duplicate proof", "empty", "privacy survived", "privacy excluded", "below threshold"} {
		t.Run(fault, func(t *testing.T) {
			v := good
			v.Mutations = slices.Clone(good.Mutations)
			f := &fakeReviewer{}
			switch fault {
			case "authority failed":
				f.err = errors.New("lost reviewer")
			case "partial":
				v.Status = "partial"
			case "manifest":
				v.Manifest = nonce()
			case "receipt":
				v.Receipt = nonce()
			case "empty":
				v.Mutations = nil
			case "privacy survived":
				v.Mutations[9].Privacy = true
			case "privacy excluded":
				v.Mutations[0].Privacy = false
			case "below threshold":
				v.Mutations[1].Killed = false
			case "no evidence":
				v.Mutations[1].Evidence = ""
			case "duplicate id":
				v.Mutations[1].ID = v.Mutations[0].ID
			case "duplicate proof":
				v.Mutations[1].Evidence = v.Mutations[0].Evidence
			}
			f.verdict = v
			_, err := r.approve(f)
			deny(t, err)
		})
	}
}

func TestCertifyPreflight(t *testing.T) {
	for _, args := range [][]string{nil, {"--game", "demo"}, {"--game", "DEMO"}, {"--game", "DEMO", "--seeds", "21"}, {"--game", "DEMO", "--reviewed", nonce()}, {"judge", "--game", "DEMO", "--verdict", "forged"}} {
		var out bytes.Buffer
		if Certify(args, &out, map[string]gate.Adapter{"DEMO": adapter()}, nil) != 2 || strings.Count(out.String(), "Next step") != 1 || strings.Contains(out.String(), "pass") {
			t.Fatal(args, &out)
		}
	}
}

func certManifest(t *testing.T) Manifest {
	t.Helper()
	a := adapter()
	orig := example(t, 1, 1)
	p, inv, err := CertificationPlan(a)
	must(t, err)
	m, _, err := prepare(a, p, inv, orig.Remote, orig.Windows)
	must(t, err)
	return m
}

func TestCertifyAuthority(t *testing.T) {
	m := certManifest(t)
	c := controller{m: m}
	p, inv, err := CertificationPlan(adapter())
	must(t, err)
	if !c.m.matches(adapter(), p, inv) {
		t.Fatal("did not bind setup")
	}
	q := c.proposal(m.Job)
	_, err = authorize(q, rehearsal{})
	deny(t, err)
	early := grant(func(Proposal) (Window, error) { return Window{0, 0, CertifyCount}, nil })
	_, err = authorize(q, early)
	deny(t, err)
	grantPrefix := grant(func(p Proposal) (Window, error) { return Window{p.Windows, p.Linux, barrier}, nil })
	_, err = authorize(q, grantPrefix)
	must(t, err)
	q.Parent, q.Attempt, q.Windows, q.Linux = nonce(), nonce(), 3, barrier
	d, err := authorize(q, grantPrefix)
	must(t, err)
	if d.Window.Linux != d.Window.Limit {
		t.Fatal("redispatched held side")
	}
	q.Windows = barrier
	_, err = authorize(q, grantPrefix)
	deny(t, err)
	_, err = authorize(q, grant(func(Proposal) (Window, error) { return Window{barrier, barrier, CertifyCount}, nil }))
	must(t, err)
	c.m.Plan.Seeds[0], c.m.Plan.Seeds[1] = c.m.Plan.Seeds[1], c.m.Plan.Seeds[0]
	if c.m.matches(adapter(), p, inv) {
		t.Fatal("changed schedule")
	}
	c.m.Plan = p
	c.m.Plan.Seeds = c.m.Plan.Seeds[:barrier]
	deny(t, c.m.validate())
}

func TestClosedCertificate(t *testing.T) {
	m := certManifest(t)
	stopped := Snapshot{Native: run.Observation{State: run.State{Status: run.Stopped, Completed: barrier, Closed: true}}}
	done := Snapshot{Native: run.Observation{State: run.State{Status: run.Done, Completed: CertifyCount, Closed: true}}}
	first := Return{Manifest: hash(m), Windows: stopped, Linux: stopped}
	last := Return{Manifest: hash(m), Parent: hash(first), Windows: done, Linux: done}
	full := side{history: []Snapshot{stopped, done}, units: make([]string, CertifyCount)}
	c := controller{m: m, returns: []Return{first, last}, parent: hash(last), w: full, l: full}
	if !c.complete() {
		t.Fatal("complete pair")
	}
	c.w.units = slices.Clone(full.units)
	c.w.units[barrier-1] = nonce()
	if c.complete() {
		t.Fatal("mismatched prefix")
	}
	c.w = full
	c.dispatch.Proposal.Attempt = nonce()
	if c.complete() {
		t.Fatal("open attempt")
	}
	c.dispatch = Dispatch{}
	c.l = side{history: []Snapshot{stopped}, units: full.units[:barrier]}
	if !matchingPrefix(c.w, c.l) {
		t.Fatal("unequal stop")
	}
	c.root = join(t.TempDir(), "job")
	must(t, bridge.MakePrivate(c.root))
	must(t, bridge.WriteNew(join(c.root, "verdict"), bytesOf(Verdict{Status: "pass", Manifest: hash(m), Receipt: c.parent})))
	fake := &fakeReviewer{}
	_, err := c.certifyStep("judge", "", fake, io.Discard)
	if err != errIncomplete || fake.calls != 0 {
		t.Fatal("partial or forged verdict reached judge")
	}
}
