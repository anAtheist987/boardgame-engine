package operator_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bge.invalid/engine/seat/launcher"
	"bge.invalid/engine/seat/operator"
	"bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/kernel/wire"
)

// Compile-time check that *host.Server satisfies operator.Host.
var _ operator.Host = (*host.Server)(nil)

const (
	testTimeout = 12 * time.Second
	waitBound   = 3 * time.Second
)

type managedHost struct {
	srv  *host.Server
	once sync.Once
	err  error
}

func (m *managedHost) Close() error {
	m.once.Do(func() {
		m.err = m.srv.Close()
	})
	return m.err
}

func openHostAt(t *testing.T, ctx context.Context, dir string) *managedHost {
	t.Helper()
	srv, err := host.Open(ctx, dir)
	if err != nil {
		t.Fatalf("host.Open(%q) failed: %v", dir, err)
	}
	mh := &managedHost{srv: srv}
	t.Cleanup(func() {
		if err := mh.Close(); err != nil {
			t.Errorf("host.Server.Close() failed: %v", err)
		}
	})
	return mh
}

func openTestHost(t *testing.T, ctx context.Context) (*managedHost, string) {
	t.Helper()
	dir := t.TempDir()
	return openHostAt(t, ctx, dir), dir
}

type boundRelay struct {
	seat       *operator.Seat
	client     *transport.Client
	closeOnce  sync.Once
	clientOnce sync.Once
}

func (b *boundRelay) CloseClient() {
	b.clientOnce.Do(func() {
		if b.client != nil {
			_ = b.client.Close()
		}
	})
}

func (b *boundRelay) Close() error {
	var closeErr error
	b.closeOnce.Do(func() {
		b.CloseClient()
		if b.seat != nil {
			closeErr = b.seat.Close()
		}
	})
	return closeErr
}

func bindRelay(t *testing.T, ctx context.Context, srv operator.Host, req table.Binding, ttl time.Duration) *boundRelay {
	t.Helper()
	seat, code := operator.Bind(ctx, srv, req, ttl, nil)
	if code != "" || seat == nil {
		t.Fatalf("operator.Bind(%+v, ttl=%v, nil) failed: seat=%v code=%q", req, ttl, seat, code)
	}
	ep := seat.Endpoint()
	if ep == "" {
		_ = seat.Close()
		t.Fatalf("operator.Bind(%+v) returned empty Endpoint()", req)
	}
	done := seat.Done()
	if done == nil {
		_ = seat.Close()
		t.Fatalf("operator.Bind(%+v) returned nil Done() channel", req)
	}
	client, err := transport.Dial(ctx, ep)
	if err != nil {
		_ = seat.Close()
		t.Fatalf("transport.Dial(%q) for %+v failed: %v", ep, req, err)
	}
	br := &boundRelay{seat: seat, client: client}
	t.Cleanup(func() {
		_ = br.Close()
	})
	return br
}

func expectBindFailClosed(t *testing.T, ctx context.Context, srv operator.Host, req table.Binding, ttl time.Duration, h *launcher.Harness, label string) string {
	t.Helper()
	seat, code := operator.Bind(ctx, srv, req, ttl, h)
	if seat != nil {
		_ = seat.Close()
		t.Fatalf("%s: expected fail-closed nil *Seat, got non-nil seat at %q (code=%q)", label, seat.Endpoint(), code)
	}
	if code == "" || !wire.ValidID(code) {
		t.Fatalf("%s: expected non-empty valid wire error code on fail-closed bind, got %q", label, code)
	}
	return code
}

func waitDone(t *testing.T, done <-chan struct{}, timeout time.Duration, label string) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		t.Fatalf("%s: Done() channel did not close within %v", label, timeout)
	}
}

func natPtr(v wire.Nat) *wire.Nat {
	return &v
}

func statusReq(match, seat string) wire.Request {
	return wire.Request{
		V:     wire.Version,
		Cmd:   "table",
		Match: match,
		Seat:  seat,
		Op:    "status",
	}
}

func readStatus(t *testing.T, ctx context.Context, client *transport.Client, match, seat string) wire.StatusData {
	t.Helper()
	req := statusReq(match, seat)
	reply := client.Call(ctx, req)
	if !reply.OK || reply.ExitCode() != wire.ExitOK {
		t.Fatalf("table status (%s/%s) failed: ok=%v exit=%d reject=%+v", match, seat, reply.OK, reply.ExitCode(), reply.Reject)
	}
	if reply.Receipt != nil {
		t.Fatalf("table status (%s/%s) unexpectedly returned game receipt: %+v", match, seat, reply.Receipt)
	}
	if !transport.Matches(req, reply) {
		t.Fatalf("table status (%s/%s) response failed transport.Matches", match, seat)
	}
	data, ok := reply.Data.(wire.StatusData)
	if !ok {
		t.Fatalf("table status (%s/%s) returned %T, want wire.StatusData", match, seat, reply.Data)
	}
	return data
}

func configurePolicy(t *testing.T, ctx context.Context, client *transport.Client, match, seat, cmdID string, pol wire.Policy) (wire.Response, wire.ConfigureData) {
	t.Helper()
	req := wire.Request{
		V:         wire.Version,
		Cmd:       "table",
		Match:     match,
		Seat:      seat,
		Op:        "configure",
		CommandID: cmdID,
		Policy:    &pol,
	}
	reply := client.Call(ctx, req)
	if !reply.OK || reply.ExitCode() != wire.ExitOK {
		t.Fatalf("table configure (%s/%s, %s) failed: ok=%v exit=%d reject=%+v", match, seat, cmdID, reply.OK, reply.ExitCode(), reply.Reject)
	}
	if reply.Receipt != nil {
		t.Fatalf("table configure (%s/%s) must never carry a game receipt: %+v", match, seat, reply.Receipt)
	}
	if !transport.Matches(req, reply) {
		t.Fatalf("table configure (%s/%s) response failed transport.Matches", match, seat)
	}
	data, ok := reply.Data.(wire.ConfigureData)
	if !ok {
		t.Fatalf("table configure (%s/%s) returned %T, want wire.ConfigureData", match, seat, reply.Data)
	}
	if data.Ack.CommandID != cmdID {
		t.Fatalf("table configure ack=%q, want %q", data.Ack.CommandID, cmdID)
	}
	return reply, data
}

func defaultEnabledPolicy(level string, overrides map[string]string) wire.Policy {
	if overrides == nil {
		overrides = map[string]string{}
	}
	return wire.Policy{
		Level:     level,
		Overrides: overrides,
		Enabled:   true,
		Orders:    []wire.Order{},
	}
}

func assertNotYours(t *testing.T, reply wire.Response, label string) {
	t.Helper()
	if reply.OK {
		t.Fatalf("%s: expected NOT_YOURS rejection, got OK response with data=%T", label, reply.Data)
	}
	if reply.Reject == nil || reply.Reject.Code != "NOT_YOURS" {
		t.Fatalf("%s: expected reject code NOT_YOURS, got %+v", label, reply.Reject)
	}
	if reply.ExitCode() != wire.ExitNotYours {
		t.Fatalf("%s: expected exit %d (ExitNotYours), got %d", label, wire.ExitNotYours, reply.ExitCode())
	}
}

func assertRelayRetired(t *testing.T, ctx context.Context, br *boundRelay, match, seat, label string) {
	t.Helper()
	waitDone(t, br.seat.Done(), waitBound, label)

	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	reply := br.client.Call(callCtx, statusReq(match, seat))
	if reply.OK {
		t.Fatalf("%s: existing stream unexpectedly succeeded after retirement: %+v", label, reply)
	}

	freshClient, err := transport.Dial(callCtx, br.seat.Endpoint())
	if err == nil {
		defer freshClient.Close()
		freshReply := freshClient.Call(callCtx, statusReq(match, seat))
		if freshReply.OK {
			t.Fatalf("%s: fresh Dial to retired endpoint %q unexpectedly succeeded: %+v", label, br.seat.Endpoint(), freshReply)
		}
	}
}

func provisionMatchChannels(ctx context.Context, srv *host.Server, match string, channels []wire.Channel) (code string, supported bool) {
	switch h := any(srv).(type) {
	case interface {
		Channels(string, []wire.Channel) string
	}:
		return h.Channels(match, channels), true
	case interface {
		Channels(context.Context, string, []wire.Channel) string
	}:
		return h.Channels(ctx, match, channels), true
	case interface {
		Channels(string, []wire.Channel) error
	}:
		if err := h.Channels(match, channels); err != nil {
			return wire.ErrorCode(err), true
		}
		return "", true
	case interface {
		SetChannels(string, []wire.Channel) string
	}:
		return h.SetChannels(match, channels), true
	case interface {
		SetChannels(string, []wire.Channel) error
	}:
		if err := h.SetChannels(match, channels); err != nil {
			return wire.ErrorCode(err), true
		}
		return "", true
	case interface {
		UpdateChannels(string, []wire.Channel) string
	}:
		return h.UpdateChannels(match, channels), true
	case interface {
		UpdateChannels(string, []wire.Channel) error
	}:
		if err := h.UpdateChannels(match, channels); err != nil {
			return wire.ErrorCode(err), true
		}
		return "", true
	default:
		return "", false
	}
}

func findCanaryLeak(v any, forbidden []string) string {
	raw, err := wire.Canonical(v)
	if err != nil {
		raw = []byte(fmt.Sprintf("%+v", v))
	}
	text := string(raw)
	for _, canary := range forbidden {
		if strings.Contains(text, canary) {
			return canary
		}
	}
	return ""
}

func assertNoCanaryLeak(t *testing.T, v any, forbidden []string, label string) {
	t.Helper()
	if canary := findCanaryLeak(v, forbidden); canary != "" {
		t.Fatalf("%s: leaked forbidden canary %q", label, canary)
	}
}

func TestIdleStatusAndOperatorConfigure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	mh, _ := openTestHost(t, ctx)
	const (
		match = "m_idle_cfg"
		seat  = "atreides"
	)

	// Before operator principal enables delegation, delegate bind must fail closed.
	expectBindFailClosed(t, ctx, mh.srv, table.Binding{
		Match: match,
		Seat:  seat,
		Role:  table.Delegate,
	}, time.Minute, nil, "delegate bind while default policy is disabled")

	principal := bindRelay(t, ctx, mh.srv, table.Binding{
		Match:  match,
		Seat:   seat,
		Role:   table.Principal,
		Create: true,
	}, time.Minute)

	select {
	case <-principal.seat.Done():
		t.Fatalf("principal seat Done() closed immediately after Bind")
	default:
	}

	// Verify DESIGN §10.2 idle defaults and §3.2 positionless envelope.
	idleResp := principal.client.Call(ctx, statusReq(match, seat))
	if !idleResp.OK || idleResp.ExitCode() != wire.ExitOK {
		t.Fatalf("idle status failed: %+v", idleResp)
	}
	if idleResp.Rev != 0 || len(idleResp.Now.Yours) != 0 || len(idleResp.Now.WaitingOn) != 0 || len(idleResp.Now.Where) != 0 {
		t.Fatalf("positionless idle status returned unexpected base guidance: rev=%d now=%+v", idleResp.Rev, idleResp.Now)
	}
	idle, ok := idleResp.Data.(wire.StatusData)
	if !ok {
		t.Fatalf("idle status data=%T, want wire.StatusData", idleResp.Data)
	}
	if idle.LeaseMs != 0 {
		t.Fatalf("idle LeaseMs=%d, want 0", idle.LeaseMs)
	}
	if idle.Delegated {
		t.Fatalf("idle Delegated=true, want false")
	}
	if idle.Policy.Level != "L2" || idle.Policy.Enabled || len(idle.Policy.Overrides) != 0 || len(idle.Policy.Orders) != 0 {
		t.Fatalf("idle default policy=%+v, want {Level:L2 Overrides:{} Enabled:false Orders:[]}", idle.Policy)
	}
	if len(idle.Channels) != 0 {
		t.Fatalf("idle Channels=%+v, want empty", idle.Channels)
	}

	// Public doctor omits match and seat and is permitted on a bound relay.
	docResp := principal.client.Call(ctx, wire.Request{V: wire.Version, Cmd: "doctor"})
	if !docResp.OK || docResp.ExitCode() != wire.ExitOK {
		t.Fatalf("doctor through principal relay failed: %+v", docResp)
	}
	if _, ok := docResp.Data.(wire.DoctorData); !ok {
		t.Fatalf("doctor returned %T, want wire.DoctorData", docResp.Data)
	}

	// Configure delegation via operator principal.
	wantPol := defaultEnabledPolicy("L0", map[string]string{"bidding": "L1"})
	cfgReply, cfgData := configurePolicy(t, ctx, principal.client, match, seat, "op_idle_cfg_000001", wantPol)
	if cfgReply.Replayed {
		t.Fatalf("initial configure unexpectedly marked replayed")
	}
	if !cfgData.Policy.Enabled || cfgData.Policy.Level != "L0" || cfgData.Policy.Overrides["bidding"] != "L1" {
		t.Fatalf("configure returned policy=%+v, want %+v", cfgData.Policy, wantPol)
	}

	afterCfg := readStatus(t, ctx, principal.client, match, seat)
	if afterCfg.Delegated || afterCfg.LeaseMs != 0 {
		t.Fatalf("status after configure before delegate bind: delegated=%v leaseMs=%d", afterCfg.Delegated, afterCfg.LeaseMs)
	}
	if !afterCfg.Policy.Enabled || afterCfg.Policy.Level != "L0" || afterCfg.Policy.Overrides["bidding"] != "L1" {
		t.Fatalf("status policy=%+v after configure, want %+v", afterCfg.Policy, wantPol)
	}

	// Nil harness starts relay only for delegate; address must never be reused.
	delegate := bindRelay(t, ctx, mh.srv, table.Binding{
		Match: match,
		Seat:  seat,
		Role:  table.Delegate,
	}, time.Minute)
	if delegate.seat.Endpoint() == principal.seat.Endpoint() {
		t.Fatalf("delegate relay reused principal endpoint %q", delegate.seat.Endpoint())
	}

	pStatus := readStatus(t, ctx, principal.client, match, seat)
	dStatus := readStatus(t, ctx, delegate.client, match, seat)
	if !pStatus.Delegated || !dStatus.Delegated {
		t.Fatalf("expected Delegated=true on both principal (%v) and delegate (%v)", pStatus.Delegated, dStatus.Delegated)
	}
	if dStatus.Policy.Level != "L0" || dStatus.Policy.Overrides["bidding"] != "L1" {
		t.Fatalf("delegate saw unexpected policy=%+v", dStatus.Policy)
	}
}

func TestFailClosedTrustedSendAndPrincipalHarness(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	mh, _ := openTestHost(t, ctx)
	const (
		match = "m_fail_closed"
		seat  = "atreides"
	)

	principal := bindRelay(t, ctx, mh.srv, table.Binding{
		Match: match,
		Seat:  seat,
		Role:  table.Principal,
	}, time.Minute)
	configurePolicy(t, ctx, principal.client, match, seat, "op_fail_cfg_000001", defaultEnabledPolicy("L0", nil))

	// Never run a real child: point Harness paths at non-existent files inside a disposable temp directory.
	fakeBinDir := t.TempDir()
	fakeHarness := &launcher.Harness{
		Executable:  filepath.Join(fakeBinDir, "never_spawn_agent.exe"),
		BGE:         filepath.Join(fakeBinDir, "bge.exe"),
		WorkdirOnly: false,
	}
	fakeWorkdirHarness := &launcher.Harness{
		Executable:  filepath.Join(fakeBinDir, "never_spawn_agent.exe"),
		BGE:         filepath.Join(fakeBinDir, "bge.exe"),
		WorkdirOnly: true,
	}

	// 1. TrustedSend must always fail closed on operator.Bind across all roles.
	for _, role := range []table.Role{table.Delegate, table.Principal, table.Observer, table.Referee} {
		expectBindFailClosed(t, ctx, mh.srv, table.Binding{
			Match:       match,
			Seat:        seat,
			Role:        role,
			TrustedSend: true,
		}, time.Minute, nil, fmt.Sprintf("TrustedSend=true relay role=%v", role))
	}
	expectBindFailClosed(t, ctx, mh.srv, table.Binding{
		Match:       match,
		Seat:        seat,
		Role:        table.Delegate,
		TrustedSend: true,
	}, time.Minute, fakeHarness, "TrustedSend=true with delegate harness")

	// 2. Non-delegate harness (especially principal harness) must fail closed.
	expectBindFailClosed(t, ctx, mh.srv, table.Binding{
		Match: match,
		Seat:  seat,
		Role:  table.Principal,
	}, time.Minute, fakeHarness, "principal with non-nil harness")
	expectBindFailClosed(t, ctx, mh.srv, table.Binding{
		Match:  match,
		Seat:   seat,
		Role:   table.Principal,
		Create: true,
	}, time.Minute, fakeWorkdirHarness, "principal Create=true with WorkdirOnly harness")
	expectBindFailClosed(t, ctx, mh.srv, table.Binding{
		Match: match,
		Seat:  seat,
		Role:  table.Principal,
	}, time.Minute, &launcher.Harness{}, "principal with empty harness struct")
	expectBindFailClosed(t, ctx, mh.srv, table.Binding{
		Match: match,
		Seat:  seat,
		Role:  table.Observer,
	}, time.Minute, fakeHarness, "observer with non-nil harness")
	expectBindFailClosed(t, ctx, mh.srv, table.Binding{
		Match: match,
		Seat:  seat,
		Role:  table.Referee,
	}, time.Minute, fakeHarness, "referee with non-nil harness")

	// 3. Invalid delegate harness must fail closed AND clean up its provisional grant.
	expectBindFailClosed(t, ctx, mh.srv, table.Binding{
		Match: match,
		Seat:  seat,
		Role:  table.Delegate,
	}, time.Minute, fakeHarness, "delegate with missing harness binary")

	// 4. Nil host, non-positive TTL, and invalid IDs or zero unknown role must fail closed.
	expectBindFailClosed(t, ctx, nil, table.Binding{
		Match: match,
		Seat:  seat,
		Role:  table.Principal,
	}, time.Minute, nil, "nil host")
	expectBindFailClosed(t, ctx, mh.srv, table.Binding{
		Match: match,
		Seat:  seat,
		Role:  table.Delegate,
	}, 0, nil, "zero TTL")
	expectBindFailClosed(t, ctx, mh.srv, table.Binding{
		Match: match,
		Seat:  seat,
		Role:  table.Delegate,
	}, -time.Second, nil, "negative TTL")
	expectBindFailClosed(t, ctx, mh.srv, table.Binding{
		Match: "",
		Seat:  seat,
		Role:  table.Principal,
	}, time.Minute, nil, "empty match ID")
	expectBindFailClosed(t, ctx, mh.srv, table.Binding{
		Match: match,
		Seat:  "-invalid-seat",
		Role:  table.Principal,
	}, time.Minute, nil, "malformed seat ID")
	var zeroRole table.Role
	if zeroRole != table.Principal && zeroRole != table.Delegate && zeroRole != table.Observer && zeroRole != table.Referee {
		expectBindFailClosed(t, ctx, mh.srv, table.Binding{
			Match: match,
			Seat:  seat,
			Role:  zeroRole,
		}, time.Minute, nil, "zero role")
	}

	// None of the failed binds above may leave a live delegate grant on the seat.
	st := readStatus(t, ctx, principal.client, match, seat)
	if st.Delegated {
		t.Fatalf("failed Bind calls leaked an unrevoked delegate grant (status.Delegated=true)")
	}

	// Valid relay-only delegate bind still works afterward, and both shell relays reject raw table send.
	delegate := bindRelay(t, ctx, mh.srv, table.Binding{
		Match: match,
		Seat:  seat,
		Role:  table.Delegate,
	}, time.Minute)

	pSend := principal.client.Call(ctx, wire.Request{
		V:         wire.Version,
		Cmd:       "table",
		Match:     match,
		Seat:      seat,
		Op:        "send",
		CommandID: "op_fail_snd_000001",
		Channel:   "pub",
		Window:    "w1",
		Text:      "raw shell send from principal relay",
	})
	assertNotYours(t, pSend, "raw table send over principal shell relay")

	dSend := delegate.client.Call(ctx, wire.Request{
		V:         wire.Version,
		Cmd:       "table",
		Match:     match,
		Seat:      seat,
		Op:        "send",
		CommandID: "op_fail_snd_000002",
		Channel:   "pub",
		Window:    "w1",
		Text:      "raw shell send from delegate relay",
	})
	assertNotYours(t, dSend, "raw table send over delegate shell relay")
}

func TestDelegatedTakeoverAndRetirements(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	mh, _ := openTestHost(t, ctx)
	const match = "m_takeover"

	// 1. Principal activity renews 15 s lease, retires active delegate immediately, and blocks re-delegation with LEASE_HELD.
	{
		const seat = "atreides"
		p := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seat, Role: table.Principal}, time.Minute)
		configurePolicy(t, ctx, p.client, match, seat, "op_take_cfg_000001", defaultEnabledPolicy("L0", nil))
		d := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seat, Role: table.Delegate}, time.Minute)

		if !readStatus(t, ctx, p.client, match, seat).Delegated {
			t.Fatalf("expected Delegated=true before takeover")
		}

		actReq := wire.Request{
			V:         wire.Version,
			Cmd:       "table",
			Match:     match,
			Seat:      seat,
			Op:        "activity",
			CommandID: "op_take_act_000001",
			Input:     "speech",
		}
		actResp := p.client.Call(ctx, actReq)
		if !actResp.OK || actResp.ExitCode() != wire.ExitOK || actResp.Receipt != nil {
			t.Fatalf("principal activity failed: %+v", actResp)
		}
		actData, ok := actResp.Data.(wire.ActivityData)
		if !ok {
			t.Fatalf("activity returned %T, want wire.ActivityData", actResp.Data)
		}
		if actData.Ack.CommandID != "op_take_act_000001" || actData.LeaseMs <= 0 || actData.LeaseMs > 15000 {
			t.Fatalf("unexpected ActivityData: %+v", actData)
		}

		assertRelayRetired(t, ctx, d, match, seat, "delegate after principal speech activity")

		afterTakeover := readStatus(t, ctx, p.client, match, seat)
		if afterTakeover.Delegated {
			t.Fatalf("expected Delegated=false after principal takeover")
		}
		if afterTakeover.LeaseMs <= 0 || afterTakeover.LeaseMs > 15000 {
			t.Fatalf("expected positive LeaseMs<=15000 after takeover, got %d", afterTakeover.LeaseMs)
		}

		code := expectBindFailClosed(t, ctx, mh.srv, table.Binding{
			Match: match,
			Seat:  seat,
			Role:  table.Delegate,
		}, time.Minute, nil, "fresh delegate bind during active principal lease")
		if code != "LEASE_HELD" {
			t.Fatalf("expected LEASE_HELD during active principal lease, got %q", code)
		}
	}

	// 2. Principal revoke retires delegate immediately and disables delegation without starting a lease.
	{
		const seat = "harkonnen"
		p := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seat, Role: table.Principal}, time.Minute)
		configurePolicy(t, ctx, p.client, match, seat, "op_take_cfg_000002", defaultEnabledPolicy("L0", nil))
		d := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seat, Role: table.Delegate}, time.Minute)

		revReq := wire.Request{
			V:         wire.Version,
			Cmd:       "table",
			Match:     match,
			Seat:      seat,
			Op:        "revoke",
			CommandID: "op_take_rev_000001",
		}
		revResp := p.client.Call(ctx, revReq)
		if !revResp.OK || revResp.ExitCode() != wire.ExitOK || revResp.Receipt != nil {
			t.Fatalf("principal revoke failed: %+v", revResp)
		}
		revData, ok := revResp.Data.(wire.RevokeData)
		if !ok || revData.Delegated || revData.Ack.CommandID != "op_take_rev_000001" {
			t.Fatalf("unexpected RevokeData: %T %+v", revResp.Data, revResp.Data)
		}

		assertRelayRetired(t, ctx, d, match, seat, "delegate after principal revoke")

		st := readStatus(t, ctx, p.client, match, seat)
		if st.Delegated || st.Policy.Enabled {
			t.Fatalf("revoke must retire delegate and disable delegation, got delegated=%v enabled=%v", st.Delegated, st.Policy.Enabled)
		}
		expectBindFailClosed(t, ctx, mh.srv, table.Binding{
			Match: match,
			Seat:  seat,
			Role:  table.Delegate,
		}, time.Minute, nil, "delegate bind after revoke disabled delegation")
	}

	// 3. Replacing policy retires active delegate grant and allows a fresh delegate under the new policy.
	{
		const seat = "emperor"
		p := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seat, Role: table.Principal}, time.Minute)
		configurePolicy(t, ctx, p.client, match, seat, "op_take_cfg_000003", defaultEnabledPolicy("L0", nil))
		d1 := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seat, Role: table.Delegate}, time.Minute)

		configurePolicy(t, ctx, p.client, match, seat, "op_take_cfg_000004", defaultEnabledPolicy("L1", map[string]string{"mentat": "L2"}))
		assertRelayRetired(t, ctx, d1, match, seat, "delegate after policy replacement")

		if readStatus(t, ctx, p.client, match, seat).Delegated {
			t.Fatalf("expected Delegated=false after policy replacement before rebind")
		}

		d2 := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seat, Role: table.Delegate}, time.Minute)
		d2Status := readStatus(t, ctx, d2.client, match, seat)
		if !d2Status.Delegated || d2Status.Policy.Level != "L1" || d2Status.Policy.Overrides["mentat"] != "L2" {
			t.Fatalf("rebound delegate saw unexpected status: %+v", d2Status)
		}
	}

	// 4. Short TTL expiration retires the seat relay and clears live delegate status.
	{
		const seat = "fremen"
		p := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seat, Role: table.Principal}, time.Minute)
		configurePolicy(t, ctx, p.client, match, seat, "op_take_cfg_000005", defaultEnabledPolicy("L0", nil))
		d := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seat, Role: table.Delegate}, 160*time.Millisecond)

		assertRelayRetired(t, ctx, d, match, seat, "delegate after TTL expiry")
		if readStatus(t, ctx, p.client, match, seat).Delegated {
			t.Fatalf("expected Delegated=false after delegate TTL expired")
		}
	}

	// 5. Explicit Seat.Close() retires relay and revokes the underlying host grant cleanly.
	{
		const seat = "guild"
		p := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seat, Role: table.Principal}, time.Minute)
		configurePolicy(t, ctx, p.client, match, seat, "op_take_cfg_000006", defaultEnabledPolicy("L0", nil))
		d := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seat, Role: table.Delegate}, time.Minute)

		if !readStatus(t, ctx, p.client, match, seat).Delegated {
			t.Fatalf("expected Delegated=true while guild delegate is open")
		}
		d.CloseClient()
		if err := d.seat.Close(); err != nil {
			t.Fatalf("Seat.Close() returned error: %v", err)
		}
		waitDone(t, d.seat.Done(), waitBound, "delegate after Seat.Close()")
		if readStatus(t, ctx, p.client, match, seat).Delegated {
			t.Fatalf("expected Delegated=false after operator Seat.Close() revoked grant")
		}
		// Repeated Close() must be safe.
		_ = d.seat.Close()
	}
}

func TestTableDedupe(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	mh, _ := openTestHost(t, ctx)
	const (
		match = "m_dedupe"
		seatA = "atreides"
		seatB = "harkonnen"
	)

	pA := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seatA, Role: table.Principal}, time.Minute)
	pB := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seatB, Role: table.Principal}, time.Minute)

	pol1 := defaultEnabledPolicy("L0", map[string]string{"storm": "L1"})
	firstReply, firstData := configurePolicy(t, ctx, pA.client, match, seatA, "op_dedup_cfg_00001", pol1)
	if firstReply.Replayed {
		t.Fatalf("initial configure must not have Replayed=true")
	}

	// Advance policy to L1 and attach a live delegate, then replay the exact first configure packet.
	pol2 := defaultEnabledPolicy("L1", map[string]string{"storm": "L2"})
	configurePolicy(t, ctx, pA.client, match, seatA, "op_dedup_cfg_00002", pol2)
	delA := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seatA, Role: table.Delegate}, time.Minute)

	retryReply, retryData := configurePolicy(t, ctx, pA.client, match, seatA, "op_dedup_cfg_00001", pol1)
	if !retryReply.Replayed {
		t.Fatalf("exact configure retry must set Replayed=true")
	}
	if retryData.Policy.Level != firstData.Policy.Level || retryData.Ack.CommandID != "op_dedup_cfg_00001" {
		t.Fatalf("exact configure retry changed cached result: got %+v, want %+v", retryData, firstData)
	}

	// Duplicate replay must not revert newer policy or retire the active delegate.
	curStatus := readStatus(t, ctx, pA.client, match, seatA)
	if !curStatus.Delegated || curStatus.Policy.Level != "L1" || curStatus.Policy.Overrides["storm"] != "L2" {
		t.Fatalf("configure replay mutated live state: %+v", curStatus)
	}
	select {
	case <-delA.seat.Done():
		t.Fatalf("configure replay unexpectedly retired newer delegate")
	default:
	}

	// Different canonical payload with the same (match, seat, commandId) must reject with ID_REUSE (exit 2).
	conflictCfg := pA.client.Call(ctx, wire.Request{
		V:         wire.Version,
		Cmd:       "table",
		Match:     match,
		Seat:      seatA,
		Op:        "configure",
		CommandID: "op_dedup_cfg_00001",
		Policy:    &pol2,
	})
	if conflictCfg.OK || conflictCfg.ExitCode() != wire.ExitRejected || conflictCfg.Reject == nil || conflictCfg.Reject.Code != "ID_REUSE" {
		t.Fatalf("conflicting configure reuse: got ok=%v exit=%d reject=%+v, want ID_REUSE exit 2", conflictCfg.OK, conflictCfg.ExitCode(), conflictCfg.Reject)
	}

	conflictOp := pA.client.Call(ctx, wire.Request{
		V:         wire.Version,
		Cmd:       "table",
		Match:     match,
		Seat:      seatA,
		Op:        "revoke",
		CommandID: "op_dedup_cfg_00001",
	})
	if conflictOp.OK || conflictOp.ExitCode() != wire.ExitRejected || conflictOp.Reject == nil || conflictOp.Reject.Code != "ID_REUSE" {
		t.Fatalf("cross-op commandId reuse: got ok=%v exit=%d reject=%+v, want ID_REUSE exit 2", conflictOp.OK, conflictOp.ExitCode(), conflictOp.Reject)
	}

	// Another seat in the same match has an independent (match, seat, commandId) dedupe namespace.
	bReply, _ := configurePolicy(t, ctx, pB.client, match, seatB, "op_dedup_cfg_00001", pol1)
	if bReply.Replayed {
		t.Fatalf("same commandId on distinct seatB was falsely treated as a replay")
	}

	// Duplicate activity must return Replayed=true and NEVER renew the 15 s lease.
	actReq := wire.Request{
		V:         wire.Version,
		Cmd:       "table",
		Match:     match,
		Seat:      seatA,
		Op:        "activity",
		CommandID: "op_dedup_act_00001",
		Input:     "key",
	}
	act1 := pA.client.Call(ctx, actReq)
	if !act1.OK || act1.Replayed {
		t.Fatalf("initial activity failed or marked replayed: %+v", act1)
	}
	waitDone(t, delA.seat.Done(), waitBound, "delegate retired by first activity")

	// Observe at least 100 ms of lease consumption before sending the
	// duplicate once. The acknowledgment alone always reports the full TTL.
	initial := act1.Data.(wire.ActivityData).LeaseMs
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	beforeRetry := readStatus(t, ctx, pA.client, match, seatA)
	for beforeRetry.LeaseMs > initial-100 {
		if beforeRetry.LeaseMs > initial {
			t.Fatalf("status exceeds initial lease: %d > %d", beforeRetry.LeaseMs, initial)
		}
		select {
		case <-ctx.Done():
			t.Fatal("lease never aged")
		case <-tick.C:
			beforeRetry = readStatus(t, ctx, pA.client, match, seatA)
		}
	}
	if beforeRetry.LeaseMs <= 0 {
		t.Fatalf("expected active lease before activity retry, got %d", beforeRetry.LeaseMs)
	}

	act2 := pA.client.Call(ctx, actReq)
	if !act2.OK || !act2.Replayed {
		t.Fatalf("duplicate activity expected OK=true Replayed=true, got %+v", act2)
	}
	afterRetry := readStatus(t, ctx, pA.client, match, seatA)
	if afterRetry.LeaseMs > beforeRetry.LeaseMs {
		t.Fatalf("duplicate activity renewed lease from %d ms up to %d ms", beforeRetry.LeaseMs, afterRetry.LeaseMs)
	}

	// Revocation blocks cached dedupe responses too (§6.1).
	rawClientB := pB.client
	_ = pB.seat.Close()
	waitDone(t, pB.seat.Done(), waitBound, "closed principal seatB")
	revokedReplay := rawClientB.Call(ctx, wire.Request{
		V:         wire.Version,
		Cmd:       "table",
		Match:     match,
		Seat:      seatB,
		Op:        "configure",
		CommandID: "op_dedup_cfg_00001",
		Policy:    &pol1,
	})
	if revokedReplay.OK {
		t.Fatalf("revoked relay returned cached dedupe response after seat retirement: %+v", revokedReplay)
	}
}

func TestSwitchedSeatAndConflictingIdentity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	mh, _ := openTestHost(t, ctx)
	const (
		match = "m_identity"
		seatA = "atreides"
		seatB = "harkonnen"
	)

	// Bind seatA without Create authority, enable delegation, and test conflicting identities & roles.
	pA := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seatA, Role: table.Principal, Create: false}, time.Minute)
	configurePolicy(t, ctx, pA.client, match, seatA, "op_switc_cfg_00001", defaultEnabledPolicy("L0", map[string]string{"owner": "L1"}))
	dA := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seatA, Role: table.Delegate}, time.Minute)
	obsA := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seatA, Role: table.Observer}, time.Minute)
	refA := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seatA, Role: table.Referee}, time.Minute)

	// Conflicting seat or match on bound principal and delegate relays -> NOT_YOURS (exit 4).
	assertNotYours(t, pA.client.Call(ctx, statusReq(match, seatB)), "principalA reading seatB status")
	assertNotYours(t, pA.client.Call(ctx, statusReq("m_foreign", seatA)), "principalA reading foreign match status")
	assertNotYours(t, dA.client.Call(ctx, statusReq(match, seatB)), "delegateA reading seatB status")
	assertNotYours(t, dA.client.Call(ctx, statusReq("m_foreign", seatA)), "delegateA reading foreign match status")
	assertNotYours(t, dA.client.Call(ctx, wire.Request{
		V:     wire.Version,
		Cmd:   "view",
		Match: match,
		Seat:  seatB,
	}), "delegateA viewing seatB")

	// Principal bound with Create=false cannot issue new.
	newReqA := wire.Request{
		V:         wire.Version,
		Cmd:       "new",
		Match:     match,
		Seat:      seatA,
		CommandID: "op_switc_new_00001",
		Game:      "DEMO",
		Config: &wire.Config{
			Scenario: "single",
			Seats:    []string{seatA},
			Variants: wire.Fields{},
		},
	}
	assertNotYours(t, pA.client.Call(ctx, newReqA), "principal Create=false calling new")
	assertNotYours(t, dA.client.Call(ctx, newReqA), "delegate calling new")

	// Delegate cannot invoke principal-only table writes or referee amend controls.
	pol := defaultEnabledPolicy("L2", nil)
	assertNotYours(t, dA.client.Call(ctx, wire.Request{
		V:         wire.Version,
		Cmd:       "table",
		Match:     match,
		Seat:      seatA,
		Op:        "configure",
		CommandID: "op_switc_cfg_00002",
		Policy:    &pol,
	}), "delegate calling table configure")
	assertNotYours(t, dA.client.Call(ctx, wire.Request{
		V:         wire.Version,
		Cmd:       "table",
		Match:     match,
		Seat:      seatA,
		Op:        "activity",
		CommandID: "op_switc_act_00001",
		Input:     "touch",
	}), "delegate calling table activity")
	assertNotYours(t, dA.client.Call(ctx, wire.Request{
		V:         wire.Version,
		Cmd:       "table",
		Match:     match,
		Seat:      seatA,
		Op:        "revoke",
		CommandID: "op_switc_rev_00001",
	}), "delegate calling table revoke")

	amendReq := wire.Request{
		V:         wire.Version,
		Cmd:       "commit",
		Match:     match,
		Seat:      seatA,
		Basis:     "ctl.amend@1",
		CommandID: "op_switc_amd_00001",
		Action: &wire.Action{
			Kind: "amend",
			Path: wire.Path{
				{Name: "kind", IDs: []string{"amend"}},
				{Name: "reason", IDs: []string{"rule_fix"}},
				{Name: "patch", IDs: []string{"patch_1"}},
			},
		},
	}
	assertNotYours(t, dA.client.Call(ctx, amendReq), "delegate calling referee amend")
	assertNotYours(t, pA.client.Call(ctx, amendReq), "principal calling referee amend")

	// Observer and Referee have no table access and cannot submit ordinary player commits.
	ordinaryCommit := wire.Request{
		V:         wire.Version,
		Cmd:       "commit",
		Match:     match,
		Seat:      seatA,
		Basis:     "p1@1",
		CommandID: "op_switc_cmt_00001",
		Action: &wire.Action{
			Kind: "finish",
			Path: wire.Path{{Name: "kind", IDs: []string{"finish"}}},
		},
	}
	for _, tc := range []struct {
		name string
		br   *boundRelay
	}{
		{"observer", obsA},
		{"referee", refA},
	} {
		assertNotYours(t, tc.br.client.Call(ctx, statusReq(match, seatA)), tc.name+" calling table status")
		assertNotYours(t, tc.br.client.Call(ctx, wire.Request{
			V:       wire.Version,
			Cmd:     "table",
			Match:   match,
			Seat:    seatA,
			Op:      "inbox",
			Channel: "pub",
			After:   natPtr(0),
		}), tc.name+" calling table inbox")
		assertNotYours(t, tc.br.client.Call(ctx, ordinaryCommit), tc.name+" calling player commit")
		doc := tc.br.client.Call(ctx, wire.Request{V: wire.Version, Cmd: "doctor"})
		if !doc.OK {
			t.Fatalf("%s doctor failed: %+v", tc.name, doc)
		}
	}

	// Switch operator seat cleanly from seatA to seatB: retire seatA relays, wait for Done(), then bind seatB.
	oldDelegateEndpoint := dA.seat.Endpoint()
	if err := dA.Close(); err != nil {
		t.Fatalf("closing seatA delegate before seat switch failed: %v", err)
	}
	assertRelayRetired(t, ctx, dA, match, seatA, "seatA delegate retired on seat switch")
	if err := pA.Close(); err != nil {
		t.Fatalf("closing seatA principal before seat switch failed: %v", err)
	}
	waitDone(t, pA.seat.Done(), waitBound, "seatA principal retired on seat switch")

	pB := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seatB, Role: table.Principal}, time.Minute)
	if pB.seat.Endpoint() == oldDelegateEndpoint {
		t.Fatalf("switched seatB reused retired seatA endpoint %q", oldDelegateEndpoint)
	}
	statusB := readStatus(t, ctx, pB.client, match, seatB)
	if statusB.Policy.Enabled || statusB.Policy.Level != "L2" || len(statusB.Policy.Overrides) != 0 {
		t.Fatalf("switched seatB inherited seatA policy state: %+v", statusB.Policy)
	}
	configurePolicy(t, ctx, pB.client, match, seatB, "op_switc_cfg_00003", defaultEnabledPolicy("L1", nil))
	dB := bindRelay(t, ctx, mh.srv, table.Binding{Match: match, Seat: seatB, Role: table.Delegate}, time.Minute)
	assertNotYours(t, dB.client.Call(ctx, statusReq(match, seatA)), "switched delegateB accessing old seatA")
	if !readStatus(t, ctx, dB.client, match, seatB).Delegated {
		t.Fatalf("switched delegateB expected Delegated=true")
	}
}

func TestRestartAndCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	storeDir := t.TempDir()
	const (
		match = "m_restart"
		seatA = "atreides"
		seatB = "harkonnen"
	)

	// Phase 1: open store, test cancellation, persist policies, dedupe records, one live delegate and one active lease.
	mh1 := openHostAt(t, ctx, storeDir)
	pA1 := bindRelay(t, ctx, mh1.srv, table.Binding{Match: match, Seat: seatA, Role: table.Principal}, time.Minute)
	polA := defaultEnabledPolicy("L0", map[string]string{"spice_blow": "L1"})
	configurePolicy(t, ctx, pA1.client, match, seatA, "op_resta_cfg_00001", polA)

	// Pre-canceled context must fail closed without leaking a delegate grant.
	preCanceled, preCancel := context.WithCancel(ctx)
	preCancel()
	expectBindFailClosed(t, preCanceled, mh1.srv, table.Binding{
		Match: match,
		Seat:  seatA,
		Role:  table.Delegate,
	}, time.Minute, nil, "Bind with pre-canceled context")
	if readStatus(t, ctx, pA1.client, match, seatA).Delegated {
		t.Fatalf("pre-canceled Bind leaked a live delegate grant")
	}

	// Canceling a live seat context must retire the relay and revoke the delegate grant.
	delCtx, delCancel := context.WithCancel(ctx)
	cancellableDel := bindRelay(t, delCtx, mh1.srv, table.Binding{
		Match: match,
		Seat:  seatA,
		Role:  table.Delegate,
	}, time.Minute)
	if !readStatus(t, ctx, pA1.client, match, seatA).Delegated {
		t.Fatalf("expected Delegated=true while cancellable delegate is live")
	}
	delCancel()
	assertRelayRetired(t, ctx, cancellableDel, match, seatA, "delegate retired by context cancellation")
	if readStatus(t, ctx, pA1.client, match, seatA).Delegated {
		t.Fatalf("expected Delegated=false after delegate context cancellation")
	}

	// Leave a fresh delegate live on seatA when the server closes so restart must prove grants do not survive reopening.
	liveDelBeforeRestart := bindRelay(t, ctx, mh1.srv, table.Binding{
		Match: match,
		Seat:  seatA,
		Role:  table.Delegate,
	}, time.Minute)
	if !readStatus(t, ctx, pA1.client, match, seatA).Delegated {
		t.Fatalf("expected seatA Delegated=true immediately before shutdown")
	}

	// Record principal activity on seatB so recovery protects a fresh 15 s lease on reopen.
	pB1 := bindRelay(t, ctx, mh1.srv, table.Binding{Match: match, Seat: seatB, Role: table.Principal}, time.Minute)
	configurePolicy(t, ctx, pB1.client, match, seatB, "op_resta_cfg_00002", defaultEnabledPolicy("L0", nil))
	actB := pB1.client.Call(ctx, wire.Request{
		V:         wire.Version,
		Cmd:       "table",
		Match:     match,
		Seat:      seatB,
		Op:        "activity",
		CommandID: "op_resta_act_00001",
		Input:     "speech",
	})
	if !actB.OK {
		t.Fatalf("seatB pre-restart activity failed: %+v", actB)
	}

	// Close principal relays and close the first host store while liveDelBeforeRestart was not explicitly closed yet.
	_ = pA1.Close()
	_ = pB1.Close()
	liveDelBeforeRestart.CloseClient()
	if err := mh1.Close(); err != nil {
		t.Fatalf("closing first host instance failed: %v", err)
	}
	_ = liveDelBeforeRestart.Close()

	// Phase 2: reopen the same store directory and verify durable state, grant clearing, dedupe survival, and lease protection.
	mh2 := openHostAt(t, ctx, storeDir)
	pA2 := bindRelay(t, ctx, mh2.srv, table.Binding{Match: match, Seat: seatA, Role: table.Principal}, time.Minute)
	stA2 := readStatus(t, ctx, pA2.client, match, seatA)
	if stA2.Delegated {
		t.Fatalf("no grants may survive reopening, but seatA reported Delegated=true after restart")
	}
	if !stA2.Policy.Enabled || stA2.Policy.Level != "L0" || stA2.Policy.Overrides["spice_blow"] != "L1" {
		t.Fatalf("seatA durable policy lost across restart: %+v", stA2.Policy)
	}

	// Table dedupe records must survive restart: exact retry replays, conflicting payload rejects with ID_REUSE.
	replayA, _ := configurePolicy(t, ctx, pA2.client, match, seatA, "op_resta_cfg_00001", polA)
	if !replayA.Replayed {
		t.Fatalf("post-restart exact configure retry did not return Replayed=true")
	}
	disabledL2 := wire.Policy{
		Level:     "L2",
		Overrides: map[string]string{},
		Enabled:   false,
		Orders:    []wire.Order{},
	}
	conflictAfterRestart := pA2.client.Call(ctx, wire.Request{
		V:         wire.Version,
		Cmd:       "table",
		Match:     match,
		Seat:      seatA,
		Op:        "configure",
		CommandID: "op_resta_cfg_00001",
		Policy:    &disabledL2,
	})
	if conflictAfterRestart.OK || conflictAfterRestart.Reject == nil || conflictAfterRestart.Reject.Code != "ID_REUSE" {
		t.Fatalf("post-restart conflicting commandId expected ID_REUSE, got %+v", conflictAfterRestart)
	}

	// Reauthorization after restart succeeds cleanly for idle seatA.
	dA2 := bindRelay(t, ctx, mh2.srv, table.Binding{Match: match, Seat: seatA, Role: table.Delegate}, time.Minute)
	if !readStatus(t, ctx, dA2.client, match, seatA).Delegated {
		t.Fatalf("reauthorized delegate after restart expected Delegated=true")
	}

	// Recovery protects a 15 s lease for seatB because seatB had durable activity.
	pB2 := bindRelay(t, ctx, mh2.srv, table.Binding{Match: match, Seat: seatB, Role: table.Principal}, time.Minute)
	stB2 := readStatus(t, ctx, pB2.client, match, seatB)
	if stB2.LeaseMs <= 0 {
		t.Fatalf("expected positive recovered LeaseMs on seatB after restart with prior activity, got %d", stB2.LeaseMs)
	}
	leaseCode := expectBindFailClosed(t, ctx, mh2.srv, table.Binding{
		Match: match,
		Seat:  seatB,
		Role:  table.Delegate,
	}, time.Minute, nil, "delegate bind on seatB during recovered post-restart lease")
	if leaseCode != "LEASE_HELD" {
		t.Fatalf("expected LEASE_HELD on seatB after restart recovery, got %q", leaseCode)
	}
}

func TestSixAgentsAndChannelPrivacy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	const match = "m_dune_six"
	seats := []string{
		"atreides",
		"harkonnen",
		"emperor",
		"fremen",
		"guild",
		"bene_gesserit",
	}
	mh := openRoom(t, ctx, match, seats)

	// 1. Configure each of the six seats independently via its own operator principal.
	principals := make([]*boundRelay, len(seats))
	for i, seat := range seats {
		p := bindRelay(t, ctx, mh.srv, table.Binding{
			Match: match,
			Seat:  seat,
			Role:  table.Principal,
		}, time.Minute)
		principals[i] = p
		markerPhase := "marker_" + seat
		configurePolicy(t, ctx, p.client, match, seat, fmt.Sprintf("op_six_cfg_%02d_0001", i), defaultEnabledPolicy("L0", map[string]string{
			markerPhase: "L1",
		}))
	}

	// 2. Bind six separate delegate agent relays simultaneously on the same match.
	agents := make([]*boundRelay, len(seats))
	endpoints := make(map[string]string, len(seats))
	for i, seat := range seats {
		ag := bindRelay(t, ctx, mh.srv, table.Binding{
			Match: match,
			Seat:  seat,
			Role:  table.Delegate,
		}, time.Minute)
		if prevSeat, dup := endpoints[ag.seat.Endpoint()]; dup {
			t.Fatalf("agent %s reused endpoint %q already assigned to %s", seat, ag.seat.Endpoint(), prevSeat)
		}
		endpoints[ag.seat.Endpoint()] = seat
		agents[i] = ag
	}

	// Exercise all six agents concurrently for isolation, cross-seat denial, and shell send denial.
	{
		var wg sync.WaitGroup
		errs := make(chan string, len(seats)*4)
		for i, seat := range seats {
			i, seat := i, seat
			otherSeat := seats[(i+1)%len(seats)]
			wg.Add(1)
			go func() {
				defer wg.Done()
				ag := agents[i]

				resp := ag.client.Call(ctx, statusReq(match, seat))
				if !resp.OK {
					errs <- fmt.Sprintf("agent %s own status failed: %+v", seat, resp.Reject)
					return
				}
				st, ok := resp.Data.(wire.StatusData)
				if !ok || !st.Delegated {
					errs <- fmt.Sprintf("agent %s unexpected status data: %+v", seat, resp.Data)
					return
				}
				if len(st.Policy.Overrides) != 1 || st.Policy.Overrides["marker_"+seat] != "L1" {
					errs <- fmt.Sprintf("agent %s saw contaminated policy overrides: %+v", seat, st.Policy.Overrides)
					return
				}

				cross := ag.client.Call(ctx, statusReq(match, otherSeat))
				if cross.OK || cross.Reject == nil || cross.Reject.Code != "NOT_YOURS" || cross.ExitCode() != wire.ExitNotYours {
					errs <- fmt.Sprintf("agent %s reading %s expected NOT_YOURS exit 4, got ok=%v exit=%d reject=%+v", seat, otherSeat, cross.OK, cross.ExitCode(), cross.Reject)
					return
				}

				rawSend := ag.client.Call(ctx, wire.Request{
					V:         wire.Version,
					Cmd:       "table",
					Match:     match,
					Seat:      seat,
					Op:        "send",
					CommandID: fmt.Sprintf("op_six_raw_%02d_0001", i),
					Channel:   "pub_landsraad",
					Window:    "w1",
					Text:      "unauthorized shell send",
				})
				if rawSend.OK || rawSend.Reject == nil || rawSend.Reject.Code != "NOT_YOURS" || rawSend.ExitCode() != wire.ExitNotYours {
					errs <- fmt.Sprintf("agent %s raw shell send expected NOT_YOURS exit 4, got ok=%v exit=%d reject=%+v", seat, rawSend.OK, rawSend.ExitCode(), rawSend.Reject)
					return
				}
			}()
		}
		wg.Wait()
		close(errs)
		for e := range errs {
			t.Fatal(e)
		}
	}

	// 3. Provision multi-party channels and verify positive delivery, quotas, canary privacy, and room rotation.
	allMembers := []string{"atreides", "bene_gesserit", "emperor", "fremen", "guild", "harkonnen"}
	w1Channels := []wire.Channel{
		{ID: "pub_landsraad", Kind: "public", Members: allMembers, Window: "w1"},
		{ID: "bilat_ah", Kind: "bilateral", Members: []string{"atreides", "harkonnen"}, Window: "w1"},
		{ID: "bilat_ef", Kind: "bilateral", Members: []string{"emperor", "fremen"}, Window: "w1"},
		{ID: "bloc_nav", Kind: "bloc", Members: []string{"atreides", "bene_gesserit", "guild"}, Window: "w1"},
	}
	chCode, supported := provisionMatchChannels(ctx, mh.srv, match, w1Channels)
	if !supported {
		t.Fatalf("host.Server exposes no public channel provisioning method (per INTERFACES.md ChannelsLocked) to exercise six-seat channel privacy")
	}
	if chCode != "" {
		t.Fatalf("provisioning w1 channels failed with code %q", chCode)
	}

	const (
		canaryPub  = "CANARY_PUB_LANDSRAAD_1100"
		canaryAH1  = "CANARY_BILAT_AH_FIRST_4410"
		canaryAH2  = "CANARY_BILAT_AH_SECOND_4411"
		canaryEF1  = "CANARY_BILAT_EF_SECRET_9921"
		canaryEF2  = "CANARY_BILAT_EF_SECOND_9922"
		canaryEF3  = "CANARY_BILAT_EF_THIRD_9923"
		canaryBloc = "CANARY_BLOC_NAV_SECRET_8832"
	)

	trustedPrincipalSend := func(speaker, chID, window, cmdID, text string) wire.Response {
		t.Helper()
		g, code := mh.srv.Grant(table.Binding{
			Match: match,
			Seat:  speaker,
			Role:  table.Principal,
		}, time.Minute)
		if code != "" || g == nil {
			t.Fatalf("srv.Grant principal speaker %s failed: code=%q", speaker, code)
		}
		defer mh.srv.Revoke(g)
		h := mh.srv.Handler(g)
		return h(ctx, wire.Request{
			V:         wire.Version,
			Cmd:       "table",
			Match:     match,
			Seat:      speaker,
			Op:        "send",
			CommandID: cmdID,
			Channel:   chID,
			Window:    window,
			Text:      text,
		})
	}

	// Test delegate TrustedSend speech driver on atreides: public quota=1, bilateral quota=2, plus send dedupe.
	{
		g, code := mh.srv.Grant(table.Binding{
			Match:       match,
			Seat:        "atreides",
			Role:        table.Delegate,
			TrustedSend: true,
		}, time.Minute)
		if code != "" || g == nil {
			t.Fatalf("srv.Grant TrustedSend delegate driver failed: code=%q", code)
		}
		h := mh.srv.Handler(g)

		pubSendReq := wire.Request{
			V:         wire.Version,
			Cmd:       "table",
			Match:     match,
			Seat:      "atreides",
			Op:        "send",
			CommandID: "op_six_snd_at_0001",
			Channel:   "pub_landsraad",
			Window:    "w1",
			Text:      canaryPub,
		}
		// A fresh delegate has no view yet. Retrying the same packet after
		// obtaining a view must work, since policy denials reserve no ID.
		if early := h(ctx, pubSendReq); early.OK || early.Reject == nil || early.Reject.Code != "CONFIRM_REQUIRED" {
			t.Fatalf("unexpected pre-view send: %v", early.Reject)
		}
		if first := h(ctx, wire.Request{V: 1, Cmd: "view", Match: match, Seat: "atreides"}); !first.OK {
			t.Fatalf("initial delegate view failed: %v", first.Reject)
		}
		rPub1 := h(ctx, pubSendReq)
		if !rPub1.OK {
			mh.srv.Revoke(g)
			t.Fatalf("TrustedSend delegate first public send failed: %+v", rPub1.Reject)
		}
		sdPub1, ok := rPub1.Data.(wire.SendData)
		if !ok || sdPub1.MessageID < 1 || sdPub1.Ack.CommandID != "op_six_snd_at_0001" {
			mh.srv.Revoke(g)
			t.Fatalf("unexpected SendData: %+v", rPub1.Data)
		}

		// Duplicate send retry must replay original MessageID without consuming quota or duplicating message.
		rPubDup := h(ctx, pubSendReq)
		if !rPubDup.OK || !rPubDup.Replayed {
			mh.srv.Revoke(g)
			t.Fatalf("duplicate TrustedSend expected OK=true Replayed=true, got %+v", rPubDup)
		}

		// Second distinct public send by delegate in w1 must fail quota (public quota = 1).
		rPub2 := h(ctx, wire.Request{
			V:         wire.Version,
			Cmd:       "table",
			Match:     match,
			Seat:      "atreides",
			Op:        "send",
			CommandID: "op_six_snd_at_0002",
			Channel:   "pub_landsraad",
			Window:    "w1",
			Text:      "OVER_QUOTA_PUBLIC_9999",
		})
		if rPub2.OK {
			mh.srv.Revoke(g)
			t.Fatalf("delegate second public send in same window unexpectedly succeeded")
		}

		// Bilateral quota for delegate is 2 per seat per window.
		for idx, txt := range []string{canaryAH1, canaryAH2} {
			rBilat := h(ctx, wire.Request{
				V:         wire.Version,
				Cmd:       "table",
				Match:     match,
				Seat:      "atreides",
				Op:        "send",
				CommandID: fmt.Sprintf("op_six_snd_ah_000%d", idx+1),
				Channel:   "bilat_ah",
				Window:    "w1",
				Text:      txt,
			})
			if !rBilat.OK {
				mh.srv.Revoke(g)
				t.Fatalf("delegate bilateral send #%d failed: %+v", idx+1, rBilat.Reject)
			}
		}
		rBilat3 := h(ctx, wire.Request{
			V:         wire.Version,
			Cmd:       "table",
			Match:     match,
			Seat:      "atreides",
			Op:        "send",
			CommandID: "op_six_snd_ah_0003",
			Channel:   "bilat_ah",
			Window:    "w1",
			Text:      "OVER_QUOTA_BILAT_9999",
		})
		if rBilat3.OK {
			mh.srv.Revoke(g)
			t.Fatalf("delegate third bilateral send in same window unexpectedly succeeded")
		}

		// Non-member channel send must fail with NOT_YOURS.
		rForeign := h(ctx, wire.Request{
			V:         wire.Version,
			Cmd:       "table",
			Match:     match,
			Seat:      "atreides",
			Op:        "send",
			CommandID: "op_six_snd_ef_0001",
			Channel:   "bilat_ef",
			Window:    "w1",
			Text:      "INTRUDER_SEND",
		})
		assertNotYours(t, rForeign, "atreides TrustedSend into emperor-fremen bilateral room")
		mh.srv.Revoke(g)

		// If issuing a second Delegate grant retired atreides's earlier harness relay, rebind atreides cleanly.
		select {
		case <-agents[0].seat.Done():
			agents[0] = bindRelay(t, ctx, mh.srv, table.Binding{
				Match: match,
				Seat:  "atreides",
				Role:  table.Delegate,
			}, time.Minute)
		default:
		}
	}

	// Human principals speak without quota (3 bilateral messages in bilat_ef succeed) and guild speaks in bloc_nav.
	for idx, txt := range []string{canaryEF1, canaryEF2, canaryEF3} {
		r := trustedPrincipalSend("emperor", "bilat_ef", "w1", fmt.Sprintf("op_six_emp_ef_000%d", idx+1), txt)
		if !r.OK {
			t.Fatalf("principal emperor bilateral send #%d failed (principals must be unlimited): %+v", idx+1, r.Reject)
		}
	}
	if r := trustedPrincipalSend("guild", "bloc_nav", "w1", "op_six_gld_bl_0001", canaryBloc); !r.OK {
		t.Fatalf("principal guild bloc send failed: %+v", r.Reject)
	}

	// Concurrently verify across all six agents that status and inbox enforce exact room membership and zero canary leaks.
	expectedMember := map[string]map[string]bool{
		"pub_landsraad": {"atreides": true, "harkonnen": true, "emperor": true, "fremen": true, "guild": true, "bene_gesserit": true},
		"bilat_ah":      {"atreides": true, "harkonnen": true},
		"bilat_ef":      {"emperor": true, "fremen": true},
		"bloc_nav":      {"atreides": true, "guild": true, "bene_gesserit": true},
	}
	channelCanaries := map[string][]string{
		"pub_landsraad": {canaryPub},
		"bilat_ah":      {canaryAH1, canaryAH2},
		"bilat_ef":      {canaryEF1, canaryEF2, canaryEF3},
		"bloc_nav":      {canaryBloc},
	}

	// Principals observe null remaining (unlimited), while delegates observe finite remaining quotas.
	for i, seat := range seats {
		pSt := readStatus(t, ctx, principals[i].client, match, seat)
		for _, ch := range pSt.Channels {
			if ch.Remaining != nil {
				t.Fatalf("principal %s channel %s expected nil Remaining (unlimited), got %d", seat, ch.ID, *ch.Remaining)
			}
		}
	}

	{
		var wg sync.WaitGroup
		errs := make(chan string, len(seats)*8)
		for i, seat := range seats {
			i, seat := i, seat
			wg.Add(1)
			go func() {
				defer wg.Done()
				ag := agents[i]

				var forbidden []string
				for chID, canaries := range channelCanaries {
					if !expectedMember[chID][seat] {
						forbidden = append(forbidden, canaries...)
					}
				}
				forbidden = append(forbidden, "OVER_QUOTA_PUBLIC_9999", "OVER_QUOTA_BILAT_9999", "INTRUDER_SEND")

				stResp := ag.client.Call(ctx, statusReq(match, seat))
				if !stResp.OK {
					errs <- fmt.Sprintf("agent %s status failed: %+v", seat, stResp.Reject)
					return
				}
				if leaked := findCanaryLeak(stResp, forbidden); leaked != "" {
					errs <- fmt.Sprintf("status %s leaked forbidden canary %q", seat, leaked)
					return
				}
				st := stResp.Data.(wire.StatusData)

				seenCh := make(map[string]wire.Channel, len(st.Channels))
				for _, ch := range st.Channels {
					if !expectedMember[ch.ID][seat] {
						errs <- fmt.Sprintf("agent %s status leaked non-member channel %+v", seat, ch)
						return
					}
					if ch.Remaining == nil {
						errs <- fmt.Sprintf("delegate %s channel %s expected finite Remaining quota, got nil", seat, ch.ID)
						return
					}
					seenCh[ch.ID] = ch
				}
				for chID, members := range expectedMember {
					if members[seat] {
						if _, ok := seenCh[chID]; !ok {
							errs <- fmt.Sprintf("agent %s status missing member channel %q", seat, chID)
							return
						}
					}
				}

				for chID, members := range expectedMember {
					inResp := ag.client.Call(ctx, wire.Request{
						V:       wire.Version,
						Cmd:     "table",
						Match:   match,
						Seat:    seat,
						Op:      "inbox",
						Channel: chID,
						After:   natPtr(0),
					})
					if leaked := findCanaryLeak(inResp, forbidden); leaked != "" {
						errs <- fmt.Sprintf("inbox %s on %s leaked forbidden canary %q", seat, chID, leaked)
						return
					}

					if !members[seat] {
						if inResp.OK || inResp.Reject == nil || inResp.Reject.Code != "NOT_YOURS" || inResp.ExitCode() != wire.ExitNotYours {
							errs <- fmt.Sprintf("non-member %s inbox(%s) expected NOT_YOURS exit 4, got ok=%v exit=%d reject=%+v", seat, chID, inResp.OK, inResp.ExitCode(), inResp.Reject)
							return
						}
						continue
					}

					if !inResp.OK {
						errs <- fmt.Sprintf("member %s inbox(%s) failed: %+v", seat, chID, inResp.Reject)
						return
					}
					inbox := inResp.Data.(wire.InboxData)
					wantTexts := channelCanaries[chID]
					if len(inbox.Messages) != len(wantTexts) {
						errs <- fmt.Sprintf("member %s inbox(%s) got %d messages (%+v), want %d", seat, chID, len(inbox.Messages), inbox.Messages, len(wantTexts))
						return
					}
					for mIdx, want := range wantTexts {
						if inbox.Messages[mIdx].Text != want {
							errs <- fmt.Sprintf("member %s inbox(%s)[%d]=%q, want %q", seat, chID, mIdx, inbox.Messages[mIdx].Text, want)
							return
						}
					}
				}
			}()
		}
		wg.Wait()
		close(errs)
		for e := range errs {
			t.Fatal(e)
		}
	}

	// 4. Room rotation on membership change must deny prior history to newcomer fremen (§10.2).
	rotatedBlocID := "bloc_nav"
	w2SameID := []wire.Channel{
		{ID: "pub_landsraad", Kind: "public", Members: allMembers, Window: "w2"},
		{ID: "bilat_ah", Kind: "bilateral", Members: []string{"atreides", "harkonnen"}, Window: "w2"},
		{ID: "bilat_ef", Kind: "bilateral", Members: []string{"emperor", "fremen"}, Window: "w2"},
		{ID: "bloc_nav", Kind: "bloc", Members: []string{"atreides", "bene_gesserit", "fremen", "guild"}, Window: "w2"},
	}
	if rotCode, _ := provisionMatchChannels(ctx, mh.srv, match, w2SameID); rotCode != "" {
		// Frozen-ID rotation: old room ID rejects mutated members, so rotated membership uses a new room ID.
		rotatedBlocID = "bloc_nav_w2"
		w2NewID := []wire.Channel{
			{ID: "pub_landsraad", Kind: "public", Members: allMembers, Window: "w2"},
			{ID: "bilat_ah", Kind: "bilateral", Members: []string{"atreides", "harkonnen"}, Window: "w2"},
			{ID: "bilat_ef", Kind: "bilateral", Members: []string{"emperor", "fremen"}, Window: "w2"},
			{ID: rotatedBlocID, Kind: "bloc", Members: []string{"atreides", "bene_gesserit", "fremen", "guild"}, Window: "w2"},
		}
		if code2, _ := provisionMatchChannels(ctx, mh.srv, match, w2NewID); code2 != "" {
			t.Fatalf("provisioning rotated w2 channels failed: sameID=%q newID=%q", rotCode, code2)
		}
		// Newcomer fremen must still be denied access to old bloc_nav history.
		oldRoomResp := agents[3].client.Call(ctx, wire.Request{
			V:       wire.Version,
			Cmd:     "table",
			Match:   match,
			Seat:    "fremen",
			Op:      "inbox",
			Channel: "bloc_nav",
			After:   natPtr(0),
		})
		assertNotYours(t, oldRoomResp, "newcomer fremen reading retired bloc_nav room")
		assertNoCanaryLeak(t, oldRoomResp, []string{canaryBloc}, "fremen old bloc_nav denial")
	}

	// Newcomer fremen reading rotatedBlocID must NEVER see pre-join canaryBloc.
	fremenBeforeW2Msg := agents[3].client.Call(ctx, wire.Request{
		V:       wire.Version,
		Cmd:     "table",
		Match:   match,
		Seat:    "fremen",
		Op:      "inbox",
		Channel: rotatedBlocID,
		After:   natPtr(0),
	})
	if !fremenBeforeW2Msg.OK {
		t.Fatalf("newcomer fremen inbox(%s) failed after joining rotated room: %+v", rotatedBlocID, fremenBeforeW2Msg.Reject)
	}
	assertNoCanaryLeak(t, fremenBeforeW2Msg, []string{canaryBloc}, "newcomer fremen rotated room inbox")

	const w2Welcome = "CANARY_BLOC_W2_WELCOME_5501"
	if r := trustedPrincipalSend("guild", rotatedBlocID, "w2", "op_six_gld_bl_0002", w2Welcome); !r.OK {
		t.Fatalf("guild send in rotated %s failed: %+v", rotatedBlocID, r.Reject)
	}
	fremenAfterW2Msg := agents[3].client.Call(ctx, wire.Request{
		V:       wire.Version,
		Cmd:     "table",
		Match:   match,
		Seat:    "fremen",
		Op:      "inbox",
		Channel: rotatedBlocID,
		After:   natPtr(0),
	})
	if !fremenAfterW2Msg.OK {
		t.Fatalf("fremen inbox(%s) after w2 message failed: %+v", rotatedBlocID, fremenAfterW2Msg.Reject)
	}
	assertNoCanaryLeak(t, fremenAfterW2Msg, []string{canaryBloc}, "fremen rotated room after w2 message")
	fremenInbox := fremenAfterW2Msg.Data.(wire.InboxData)
	if len(fremenInbox.Messages) != 1 || fremenInbox.Messages[0].Text != w2Welcome {
		t.Fatalf("fremen rotated inbox got %+v, want single w2 message %q", fremenInbox.Messages, w2Welcome)
	}

	// Non-members harkonnen and emperor remain excluded from rotatedBlocID.
	for _, idx := range []int{1, 2} {
		denied := agents[idx].client.Call(ctx, wire.Request{
			V:       wire.Version,
			Cmd:     "table",
			Match:   match,
			Seat:    seats[idx],
			Op:      "inbox",
			Channel: rotatedBlocID,
			After:   natPtr(0),
		})
		assertNotYours(t, denied, seats[idx]+" reading rotated bloc room")
		assertNoCanaryLeak(t, denied, []string{canaryBloc, w2Welcome}, seats[idx]+" rotated bloc denial")
	}
}
