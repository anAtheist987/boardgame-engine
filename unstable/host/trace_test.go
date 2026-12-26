//go:build bge_test

package host

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"bge.invalid/engine/unstable/storage"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
)

// The public X synthetic seed and this bound reject counter zero and accept
// counter one. No search or trial run is needed.
const traceBound = (1<<64)/2049 + 1

func traceSeed() [32]byte { return [32]byte{30: 0x3f, 31: 0xff} }

// A's first action draws and publishes only to A. B must remain silent.
// The next action has a different trace (no draws, both seats observe it).
type traceProvider struct{ sampleProvider }

func (p *traceProvider) Apply(tx *exec.Tx[sampleState], seat, key string, a wire.Action) error {
	if a.Kind == "deny" {
		return exec.Reject("ILLEGAL", "", wire.Refs{"TEST:rules#1"})
	}
	if a.Kind != "private" {
		return p.sampleProvider.Apply(tx, seat, key, a)
	}
	n, err := tx.Draw(traceBound, wire.Refs{"TEST:rules#1"})
	if err != nil {
		return err
	}
	body, err := wire.Canonical(struct{ Roll int64 }{n % 1000})
	if err != nil {
		return err
	}
	return tx.Emit(exec.Fact{Kind: "private", Ver: 1, RuleRef: wire.Refs{"TEST:rules#1"}, Audience: []string{"A"}, Body: body})
}

func (p *traceProvider) Observe(s sampleState, seat string) (wire.View, error) {
	if s.Turn == 2 && seat == "B" {
		s.Turn = 1
		s.Roll = 0
	}
	return p.sampleProvider.Observe(s, seat)
}

func (p *traceProvider) Redact(f exec.Fact, seat string) (*wire.VisibleEvent, error) {
	if f.Kind == "private" {
		return nil, nil
	}
	return p.sampleProvider.Redact(f, seat)
}

func traceHost(t *testing.T, dir string) *Server {
	t.Helper()
	s := openServer(t, dir)
	f := exec.Bind[sampleState](&traceProvider{}, probeFactory(&probeEngine{}).Versions, "uncertified")
	if err := s.Register(f); err != nil {
		t.Fatal(err)
	}
	seed := traceSeed()
	s.TestSetup(&seed, "")
	return s
}

func traceDigest(t *testing.T, v any) string {
	t.Helper()
	d, err := wire.Digest(v)
	if err != nil {
		t.Fatal("fixture encoding")
	}
	return d
}

func expectedAttempts(t *testing.T) []map[string]any {
	t.Helper()
	// Independent §5.2 calculation, including the rejected sample's fields.
	seed := traceSeed()
	var attempts []map[string]any
	for counter := uint64(0); counter < 2; counter++ {
		sum := sha256.Sum256(binary.BigEndian.AppendUint64(seed[:], counter))
		x := binary.BigEndian.Uint64(sum[:8])
		accepted := x >= ((1 << 64) % traceBound)
		if accepted != (counter == 1) {
			t.Fatal("bad fixed draw fixture")
		}
		attempt := map[string]any{"counter": strconv.FormatUint(counter, 10), "bound": int64(traceBound), "raw": strconv.FormatUint(x, 10),
			"accepted": accepted, "ruleRef": []string{"TEST:rules#1"}}
		if accepted {
			attempt["result"] = int64(x % traceBound)
		}
		attempts = append(attempts, attempt)
	}
	return attempts
}

func getTrace(t *testing.T, s *Server) TraceData {
	t.Helper()
	trace, err := s.TestTrace("m1")
	if err != nil {
		t.Fatal("trace failed")
	}
	d := sampleDigest(t, s)
	if d.Seq != trace.Seq || d.StateHash != trace.StateHash || d.RNGCounter != trace.RNGCounter ||
		!reflect.DeepEqual(trace.ViewHashes, d.ViewHashes) || trace.DecisionsDigest != traceDigest(t, d.OpenPrompts) {
		t.Fatal("trace and digest disagree")
	}
	return trace
}

func authorizedBatch(t *testing.T, s *Server, seat string, after int64) []wire.VisibleEvent {
	t.Helper()
	g, code := s.Grant(table.Binding{Match: "m1", Seat: seat, Role: table.Principal}, time.Minute)
	if code != "" {
		t.Fatal("log grant")
	}
	defer s.Revoke(g)
	reply := s.Handler(g)(t.Context(), wire.Request{V: 1, Cmd: "log", Match: "m1", Seat: seat, After: &after, Limit: 50})
	page, ok := reply.Data.(wire.LogData)
	if !ok {
		t.Fatal("log refused")
	}
	visible := make([]wire.VisibleEvent, len(page.Events))
	for i, event := range page.Events {
		visible[i] = event.Event
	}
	return visible
}

func TestTraceFrontier(t *testing.T) {
	dir := t.TempDir()
	s := traceHost(t, dir)
	h := s.Handler(principal(t, s))
	create := newTraceRequest()
	if r := h(t.Context(), create); !r.OK {
		t.Fatal("create refused")
	}
	created := getTrace(t, s)
	empty := traceDigest(t, []wire.VisibleEvent{})
	if created.Seq != 1 || created.RNGCounter != 0 || created.RNGTraceDigest != empty || created.DecisionsDigest == empty {
		t.Fatal("creation evidence")
	}
	after := map[string]int64{}
	for _, seat := range create.Config.Seats {
		events := authorizedBatch(t, s, seat, 0)
		if len(events) == 0 || created.EventDigests[seat] != traceDigest(t, events) {
			t.Fatal("creation events")
		}
		after[seat] = int64(len(events))
	}
	initialPrompt := sampleDigest(t, s).OpenPrompts[0]
	first := sampleCommit(t, s, "private")
	private := getTrace(t, s)
	attempts := expectedAttempts(t)
	if private.Seq != 2 || private.RNGCounter != 2 || private.RNGTraceDigest != traceDigest(t, attempts) || private.RNGTraceDigest == traceDigest(t, attempts[1:]) {
		t.Fatal("full attempt evidence including rejection")
	}
	for _, seat := range create.Config.Seats {
		events := authorizedBatch(t, s, seat, after[seat])
		if (seat == "B") != (len(events) == 0) || private.EventDigests[seat] != traceDigest(t, events) {
			t.Fatal("private or silent seat events")
		}
		after[seat] += int64(len(events))
	}
	if private.ViewHashes["B"] != created.ViewHashes["B"] {
		t.Fatal("silent view changed")
	}
	if r := h(t.Context(), create); !r.Replayed || !r.OK || !reflect.DeepEqual(private, getTrace(t, s)) {
		t.Fatal("old receipt rewound trace")
	}
	prompt := sampleDigest(t, s).OpenPrompts[0]
	denied := wire.Request{V: 1, Cmd: "commit", Match: "m1", Seat: "A", CommandID: "trace_denied_0001",
		Basis: prompt.ID + "@" + strconv.FormatInt(prompt.Ver, 10), Action: &wire.Action{Kind: "deny", Path: wire.Path{{Name: "kind", IDs: []string{"deny"}}}}}
	if r := h(t.Context(), denied); r.ExitCode() != 2 || !reflect.DeepEqual(private, getTrace(t, s)) {
		t.Fatal("reject changed trace")
	}
	if s.TestCheckpoint("m1") != nil || s.Close() != nil {
		t.Fatal("checkpoint restart")
	}
	s = traceHost(t, dir)
	if !reflect.DeepEqual(private, getTrace(t, s)) {
		t.Fatal("recovered wrong head after rejection")
	}
	sampleCommit(t, s, "answer")
	terminal := getTrace(t, s)
	if terminal.Seq != 3 || terminal.RNGCounter != 2 || terminal.RNGTraceDigest != empty || terminal.DecisionsDigest != empty {
		t.Fatal("latest batch and cumulative count")
	}
	for _, seat := range create.Config.Seats {
		events := authorizedBatch(t, s, seat, after[seat])
		if len(events) == 0 || terminal.EventDigests[seat] != traceDigest(t, events) {
			t.Fatal("terminal event delta")
		}
	}
	old := wire.Request{V: 1, Cmd: "commit", Match: "m1", Seat: "A", CommandID: first.Receipt.CommandID,
		Basis: initialPrompt.ID + "@" + strconv.FormatInt(initialPrompt.Ver, 10), Action: &wire.Action{Kind: "private", Path: wire.Path{{Name: "kind", IDs: []string{"private"}}}}}
	if r := s.Handler(principal(t, s))(t.Context(), old); !r.Replayed || !r.OK || !reflect.DeepEqual(terminal, getTrace(t, s)) {
		t.Fatal("terminal retry replaced latest head")
	}
	s.Close()
	reopened := traceHost(t, dir)
	if !reflect.DeepEqual(terminal, getTrace(t, reopened)) {
		t.Fatal("restart after suffix")
	}
}

func TestTraceClosedFieldsAndCache(t *testing.T) {
	p := &sampleProvider{}
	dir := sampleSetup(t, p, false)
	s := sampleServer(t, dir, p)
	before := cloneFiles(t, dir)
	a := getTrace(t, s)
	packet, err := wire.Canonical(a)
	if err != nil {
		t.Fatal("trace encoding")
	}
	var fields map[string]json.RawMessage
	names := []string{"seq", "rngCounter", "stateHash", "viewHashes", "decisionsDigest", "rngTraceDigest", "eventDigests"}
	if json.Unmarshal(packet, &fields) != nil || len(fields) != len(names) {
		t.Fatal("trace field count")
	}
	for _, name := range names {
		if _, ok := fields[name]; !ok {
			t.Fatal("trace shape")
		}
	}
	a.ViewHashes["A"] = "changed"
	delete(a.EventDigests, "B")
	again := getTrace(t, s)
	if again.ViewHashes["A"] == "changed" || again.EventDigests["B"] == "" {
		t.Fatal("caller changed cached evidence")
	}
	if !reflect.DeepEqual(before, cloneFiles(t, dir)) {
		t.Fatal("trace wrote to disposable store")
	}
	if _, err := s.TestResample("m1", "A", [32]byte{7}); err != nil {
		t.Fatal(err)
	}
	sampled := getTrace(t, s)
	if sampled.StateHash == again.StateHash || sampled.ViewHashes["B"] == again.ViewHashes["B"] || sampled.ViewHashes["A"] != again.ViewHashes["A"] ||
		!reflect.DeepEqual(sampled.EventDigests, again.EventDigests) {
		t.Fatal("stale cached trace after sample")
	}
	s.Close()
	if !reflect.DeepEqual(sampled, getTrace(t, sampleServer(t, dir, p))) {
		t.Fatal("sampled head changed on restart")
	}
}

func TestTraceUnavailable(t *testing.T) {
	dir := t.TempDir()
	s := traceHost(t, dir)
	for _, id := range []string{"", "../unknown", "missing"} {
		if data, err := s.TestTrace(id); err != ErrStore || !reflect.DeepEqual(data, TraceData{}) {
			t.Fatal("unavailable trace")
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatal("trace created match files")
	}
	h := s.Handler(principal(t, s))
	if r := h(t.Context(), wire.Request{V: 1, Cmd: "test-ctl", Op: "trace", Match: "m1"}); r.OK || r.Data != nil {
		t.Fatal("operator control available on seat stream")
	}
	if r := h(t.Context(), wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: "A"}); r.ExitCode() != 4 {
		t.Fatal("expected unavailable match")
	}
	if _, err := s.TestTrace("m1"); err == nil {
		t.Fatal("read manufactured a successful step")
	}
	if s.Close() != nil {
		t.Fatal("close")
	}
	if _, err := s.TestTrace("m1"); err == nil {
		t.Fatal("closed server")
	}
	p := &sampleProvider{}
	dir = sampleSetup(t, p, false)
	s = sampleServer(t, dir, p)
	_ = getTrace(t, s)
	m := s.slot("m1")
	m.mu.Lock()
	m.suspend()
	m.mu.Unlock()
	if _, err := s.TestTrace("m1"); err == nil {
		t.Fatal("served suspended match")
	}
	s.Close()
	path := filepath.Join(m.dir, "rules.jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal("fixture")
	}
	if _, err := f.WriteString("{"); err != nil || f.Close() != nil {
		t.Fatal("fixture write")
	}
	before := cloneFiles(t, dir)
	s = sampleServer(t, dir, p)
	if _, err := s.TestTrace("m1"); err == nil || !reflect.DeepEqual(before, cloneFiles(t, dir)) {
		t.Fatal("trace repaired a torn tail")
	}
}

func TestTraceSkippedCaptures(t *testing.T) {
	dir := t.TempDir()
	s := traceHost(t, dir)
	if !s.Handler(principal(t, s))(t.Context(), newTraceRequest()).OK {
		t.Fatal("creation")
	}
	_ = getTrace(t, s)
	sampleCommit(t, s, "private")
	sampleCommit(t, s, "answer")
	got := getTrace(t, s)
	if got.Seq != 3 || got.RNGCounter != 2 || got.RNGTraceDigest != traceDigest(t, []string{}) {
		t.Fatal("lost attempts between captures")
	}
	s.Close()
	if !reflect.DeepEqual(got, getTrace(t, traceHost(t, dir))) {
		t.Fatal("cold and incremental trace differ")
	}
}

func newTraceRequest() wire.Request {
	r := newRequest()
	r.Config.Seats = []string{"B", "A"}
	return r
}

type bothSeats struct{ sampleProvider }

func (p *bothSeats) Decisions(s sampleState, seat string) ([]exec.Decision, error) {
	w, err := exec.Open("all", []string{"B", "A"})
	if err != nil {
		return nil, err
	}
	return []exec.Decision{{Key: "answer", Context: "window", Join: "all", Window: &w, Tags: []string{"forced"}, RuleRef: wire.Refs{"TEST:rules#1"}}}, nil
}

func (p *bothSeats) Status(s sampleState, seat string) (exec.Status, error) {
	return exec.Status{Where: []string{"response"}, Shared: "window"}, nil
}

func TestTraceDecisionOrder(t *testing.T) {
	s := openServer(t, t.TempDir())
	f := exec.Bind[sampleState](&bothSeats{}, probeFactory(&probeEngine{}).Versions, "uncertified")
	if s.Register(f) != nil {
		t.Fatal("factory")
	}
	create := newTraceRequest()
	if reply := s.Handler(principal(t, s))(t.Context(), create); !reply.OK {
		t.Fatal("creation", reply.ExitCode())
	}
	var want []wire.Prompt
	for _, seat := range create.Config.Seats {
		g, code := s.Grant(table.Binding{Match: "m1", Seat: seat, Role: table.Principal}, time.Minute)
		if code != "" {
			t.Fatal("grant")
		}
		res := s.Handler(g)(t.Context(), wire.Request{V: 1, Cmd: "view", Match: "m1", Seat: seat})
		data, ok := res.Data.(wire.ViewData)
		if !ok || len(data.View.Prompts) != 1 {
			t.Fatal("missing prompt")
		}
		want = append(want, data.View.Prompts...)
	}
	got := getTrace(t, s)
	if got.DecisionsDigest != traceDigest(t, want) {
		t.Fatal("setup order lost")
	}
	want[0].Ver++
	if got.DecisionsDigest == traceDigest(t, want) {
		t.Fatal("prompt version omitted")
	}
}

func TestTraceEvidenceCategories(t *testing.T) {
	seats := []string{"A", "B"}
	d := DigestData{Seq: 2, RNGCounter: 2, StateHash: traceDigest(t, "state"), ViewHashes: map[string]string{"A": traceDigest(t, "A"), "B": traceDigest(t, "B")}, OpenPrompts: []wire.Prompt{}}
	attempts := expectedAttempts(t)
	random, err := wire.Canonical(attempts)
	if err != nil {
		t.Fatal("fixture")
	}
	head := storage.Step{Seq: d.Seq, Random: random, Batches: map[string][]wire.VisibleEvent{"A": {{Kind: "example", Source: "engine", RuleRef: wire.Refs{"TEST:rules#1"}, Fields: wire.Fields{}}}}}
	want, err := traceFromHead(d, &head, seats)
	if err != nil {
		t.Fatal("head evidence")
	}
	attempts[0]["raw"] = "0"
	mutated := head
	mutated.Random, err = wire.Canonical(attempts)
	if err != nil {
		t.Fatal("fixture")
	}
	got, err := traceFromHead(d, &mutated, seats)
	if err != nil || got.RNGTraceDigest == want.RNGTraceDigest {
		t.Fatal("rejected attempt undetected")
	}
	got.RNGTraceDigest = want.RNGTraceDigest
	if !reflect.DeepEqual(got, want) {
		t.Fatal("wrong mismatch category")
	}
	head.Batches["A"][0].Kind = "different"
	got, err = traceFromHead(d, &head, seats)
	if err != nil || got.EventDigests["A"] == want.EventDigests["A"] {
		t.Fatal("seat event undetected")
	}
	got.EventDigests["A"] = want.EventDigests["A"]
	if !reflect.DeepEqual(got, want) {
		t.Fatal("wrong mismatch category")
	}
	for _, bad := range []storage.Step{{Seq: 2, Random: nil, Batches: head.Batches}, {Seq: 2, Random: []byte("null"), Batches: head.Batches},
		{Seq: 2, Random: random}, {Seq: 2, Random: random, Batches: map[string][]wire.VisibleEvent{"other": head.Batches["A"]}}} {
		if _, err := traceFromHead(d, &bad, seats); err == nil {
			t.Fatal("accepted incomplete evidence")
		}
	}
}
