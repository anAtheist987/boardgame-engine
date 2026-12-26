package paired

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"os"
	"strings"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/game"
	"bge.invalid/engine/gate"
	"bge.invalid/engine/gate/paired/bridge"
	"bge.invalid/engine/gate/run"
	runcli "bge.invalid/engine/gate/run/cli"
	"bge.invalid/engine/gate/stream"
	"bge.invalid/engine/gate/testgame"
	"bge.invalid/engine/gate/trace/journal"
	"bge.invalid/engine/gate/trace/scope"
	"bge.invalid/engine/wire"
)

func adapter() gate.Adapter { g := demo.Game(); return gate.Adapter{Game: g, Setups: g.GateSetups} }

func synthetic(id string) gate.Adapter {
	g := testgame.Plugin()
	g.ID = id
	g.Load = func(string) (game.Factory, error) {
		v := testgame.Versions()
		v.Game = id
		return game.Bind[testgame.State](&testgame.Game{}, v, "uncertified"), nil
	}
	return gate.Adapter{Game: g, Setups: g.GateSetups}
}

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "reserve", "review":
			os.Exit(testRelay(os.Args[1], os.Args[2]))
		case "work-window", "guard":
			runcli.Main()
			os.Exit(0)
		case "gate":
			catalog := map[string]gate.Adapter{"DEMO": adapter(), "relay": synthetic("relay"), "ReLay:1": synthetic("ReLay:1")}
			if Run(os.Args[3:], os.Stdout, catalog, nil) != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func prepareSynthetic(t *testing.T, id string) Manifest {
	t.Helper()
	a := synthetic(id)
	m := example(t, 1, 1)
	m.Plan.Game, m.Scope[0].ID = id, id
	f, err := a.Factory()
	must(t, err)
	m.Windows.Catalog = hash([]any{f.Versions, a.Setups, a.Limits, a.Game.GateSchedule})
	got, raw, err := prepare(a, m.Plan, m.Scope, m.Remote, m.Windows)
	must(t, err)
	var p stream.Plan
	if !stream.Decode(raw, &p) || p.Game != id || p.WireGame != id || got.Pins.Game != id {
		t.Fatal("changed ID")
	}
	must(t, p.Validate("smoke", got.Scope))
	p.WireGame = "RELAY"
	deny(t, p.Validate("smoke", got.Scope))
	_, _, err = openStream(got, got.Windows, io.Discard)
	must(t, err)
	return got
}

func TestPrepareExactID(t *testing.T) {
	for _, id := range []string{"relay", "ReLay:1", "_0.A-b", strings.Repeat("z", 96)} {
		m := prepareSynthetic(t, id)
		a := synthetic(id)
		wrong := scope.Inventory{{ID: "RELAY", Modes: []string{"smoke"}}}
		_, _, err := prepare(a, m.Plan, wrong, m.Remote, m.Windows)
		deny(t, err)
		m.Plan.Game = "RELAY"
		_, _, err = prepare(a, m.Plan, wrong, m.Remote, m.Windows)
		deny(t, err)
		_, err = m.tracePlan()
		deny(t, err)
	}
	for _, id := range []string{"relay", "RELAY"} {
		inv := scope.Inventory{{ID: id, Modes: []string{"smoke"}}}
		for _, game := range []string{"relay", "RELAY"} {
			for _, wireID := range []string{"relay", "RELAY"} {
				if inv.Allows(game, wireID, "smoke", nil) != (game == id && wireID == id) {
					t.Fatal("case alias", id, game, wireID)
				}
			}
		}
	}
	for _, id := range []string{"", ":relay", "a/b", strings.Repeat("z", 97)} {
		inv := scope.Inventory{{ID: id, Modes: []string{"smoke"}}}
		if inv.Allows(id, id, "smoke", nil) {
			t.Fatal("invalid ID", id)
		}
	}
}
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func deny(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("accepted negative control")
	}
}
func example(t *testing.T, count, prefix int) Manifest {
	t.Helper()
	a := adapter()
	f, err := a.Factory()
	must(t, err)
	n := Native{"windows", "amd64", "go-test", strings.Repeat("1", 40), "bge_test", nonce(), nonce(), "/bge", "/runner", hash([]any{f.Versions, a.Setups, a.Limits, a.Game.GateSchedule})}
	cfg, err := wire.Canonical(a.Setups[0])
	must(t, err)
	m := Manifest{Job: nonce(), Remote: nonce(), Plan: Plan{Version: Version, Game: a.Game.ID, Policy: Policy, WindowsWidth: 4, LinuxWidth: 2, Prefix: prefix}, Windows: n, Linux: n, Pins: f.Versions, Setups: []string{string(cfg)}, Scope: scope.Inventory{{ID: a.Game.ID, Modes: []string{"smoke"}}}}
	m.Origin = "pair-" + m.Job[:24]
	m.Linux.OS = "linux"
	for i := range count {
		m.Plan.Seeds = append(m.Plan.Seeds, Seed{0, uint64(i)})
	}
	raw, err := m.tracePlan()
	must(t, err)
	m.Trace = bridge.Sum(raw)
	return m
}

type grant func(Proposal) (Window, error)

func (g grant) Reserve(p Proposal) (Window, error) { return g(p) }

func TestAuthority(t *testing.T) {
	m := example(t, 22, 21)
	p := Proposal{m, m.Job, "", 0, 0}
	_, err := authorize(p, nil)
	deny(t, err)
	_, err = authorize(p, grant(func(Proposal) (Window, error) { return Window{0, 0, 22}, nil }))
	deny(t, err)
	_, err = authorize(p, grant(func(Proposal) (Window, error) { return Window{0, 0, 21}, errors.New("lost ack") }))
	deny(t, err)
	p.Attempt, p.Parent, p.Windows, p.Linux = nonce(), nonce(), 3, 21
	_, err = authorize(p, rehearsal{})
	deny(t, err)
	d, err := authorize(p, rehearsal{p.Parent})
	must(t, err)
	if d.Window != (Window{3, 21, 21}) {
		t.Fatal("wrong held side")
	}
	for _, w := range []Window{{3, 21, 22}, {0, 21, 21}, {3, 20, 21}} {
		deny(t, p.check(w))
	}
	p.Windows = 21
	_, err = authorize(p, rehearsal{p.Parent})
	deny(t, err)
	_, err = authorize(p, grant(func(got Proposal) (Window, error) {
		if hash(got) != hash(p) {
			t.Fatal("wrong proposed identity")
		}
		return Window{21, 21, 22}, nil
	}))
	must(t, err)
}

func TestPinnedInventory(t *testing.T) {
	m := example(t, 2, 2)
	m.Scope[0].ID = "OTHER"
	_, err := m.tracePlan()
	deny(t, err)
	m.Scope[0].ID = m.Plan.Game
	m.Scope[0].Setups = []string{"sha256:" + nonce()}
	_, err = m.tracePlan()
	deny(t, err)
	m = example(t, 2, 2)
	m.Windows.OS, m.Linux.OS = m.Linux.OS, m.Windows.OS
	m.Trace = hash(m.Plan)
	var replaced Manifest
	if !bridge.Canonical(bytesOf(m), &replaced) || hash(replaced) != hash(m) {
		t.Fatal("invalid control")
	}
	_, err = replaced.tracePlan()
	deny(t, err)
}

type failTransport struct {
	t     *testing.T
	calls int
}

func (f *failTransport) Call(args ...string) (string, error) {
	f.calls++
	if args[0] != "sh" || !strings.Contains(args[2], " launch ") {
		f.t.Fatal("unexpected transport call")
	}
	return "", refused
}
func TestLostDispatch(t *testing.T) {
	root := join(t.TempDir(), "job")
	must(t, bridge.MakePrivate(root))
	f := &failTransport{t: t}
	c := controller{root: root, m: example(t, 2, 2), remote: remoteSite{f, "/tmp"}}
	must(t, c.history())
	deny(t, c.launch(nil, false))
	if f.calls != 0 || !bridge.Absent(c.dir) {
		t.Fatal("dispatch without approval")
	}
	deny(t, c.launch(rehearsal{}, false))
	deny(t, c.history())
	if f.calls != 1 || !bridge.Absent(c.native()) || bridge.Absent(join(c.dir, "dispatch")) {
		t.Fatal("lost reservation")
	}
}

func TestTransferCustody(t *testing.T) {
	dir := join(t.TempDir(), "transfer")
	must(t, bridge.MakePrivate(dir))
	out := join(dir, "out")
	must(t, os.Mkdir(out, 0700))
	pin := strings.Repeat("1", 40)
	data := []byte("a complete transport")
	snap := Snapshot{Archive: bridge.Sum(data)}
	for name, b := range map[string][]byte{"commit": []byte(pin + "\n"), "exit": []byte("0\n"), "log": []byte(hash(snap) + "\n"), "out/receipt": bytesOf(snap), "out/run.tar": data} {
		must(t, bridge.WriteNew(join(dir, name), b))
	}
	must(t, transfer(dir, pin, snap))
	must(t, os.Truncate(join(out, "run.tar"), int64(len(data)/2)))
	deny(t, transfer(dir, pin, snap))
	must(t, os.WriteFile(join(out, "run.tar"), data, 0600))
	must(t, os.WriteFile(join(dir, "exit"), []byte("1\n"), 0600))
	deny(t, transfer(dir, pin, snap))
}

func TestCompareRejectsDrift(t *testing.T) {
	m := example(t, 1, 1)
	var inputs [5]io.Reader
	raw, _ := m.tracePlan()
	inputs[0] = bytes.NewReader(raw)
	var unit bytes.Buffer
	must(t, capture(adapter(), 0, Seed{}, &unit))
	var sample stream.Terminal
	part, err := journal.Unpack(unit.Bytes(), &sample)
	must(t, err)
	var files [4][]byte
	for i, n := range []Native{m.Windows, m.Linux} {
		var buf bytes.Buffer
		w, a, err := openStream(m, n, &buf)
		must(t, err)
		must(t, w.ResumeUnit(part))
		must(t, w.CheckTerminal(bytesOf(sample)))
		a.Samples = append(a.Samples, sample)
		files[2*i] = bytesOf(a)
		must(t, w.Close(files[2*i]))
		files[2*i+1] = buf.Bytes()
	}
	compare := func() error {
		inputs[0] = bytes.NewReader(raw)
		for i, b := range files {
			inputs[i+1] = bytes.NewReader(b)
		}
		_, err := stream.Compare("smoke", inputs, m.Scope)
		return err
	}
	must(t, compare())
	i := bytes.Index(files[3], []byte("stateHash")) + len("stateHash") + 10
	files[3][i] ^= 1
	deny(t, compare())
	// No footer is available for interrupted walks.
	m = example(t, 2, 2)
	w, _, err := openStream(m, m.Windows, io.Discard)
	must(t, err)
	must(t, w.ResumeUnit(part))
	sample.Counter++
	deny(t, w.CheckTerminal(bytesOf(sample)))
}

var retained = flag.String("paired-root", "", "also reread a private closed pair without dispatch")
var receipt = flag.String("paired-receipt", "", "independently retained return digest")

func TestClosedPair(t *testing.T) {
	m := example(t, 1, 1)
	stopped := run.Observation{State: run.State{Status: run.Stopped, Completed: 1, Closed: true}}
	done := run.Observation{State: run.State{Status: run.Done, Completed: 1, Closed: true}}
	c := controller{m: m, w: side{history: []Snapshot{{Native: stopped}}}, l: side{history: []Snapshot{{Native: done}}}}
	var out bytes.Buffer
	must(t, c.report(&out))
	if !strings.Contains(out.String(), "no final comparison") || strings.Contains(out.String(), "matched") {
		t.Fatal("stop on the last unit reached comparison")
	}
	must(t, c.l.add("", m, m.Linux, c.l.last(), run.Observation{}, 1, false))
	deny(t, c.l.add("", m, m.Linux, c.l.last(), done, 1, false))
	changed := c.l.last()
	changed.Archive = nonce()
	deny(t, c.l.add("", m, m.Linux, changed, run.Observation{}, 1, false))
	if *retained == "" && *receipt == "" {
		return
	}
	c = controller{root: *retained}
	if !bridge.Private(c.root) || !bridge.HashRE.MatchString(*receipt) {
		t.Fatal("retained job or receipt")
	}
	must(t, load(join(c.root, "manifest"), &c.m))
	must(t, c.history())
	if c.parent != *receipt || c.dispatch.Proposal.Attempt != "" {
		t.Fatal("unreviewed return")
	}
	out.Reset()
	must(t, c.report(&out))
	if !strings.Contains(out.String(), "reference smoke comparison matched") {
		t.Fatal("incomplete pair")
	}
}
