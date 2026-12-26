package proof

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/gametest"
	"bge.invalid/engine/unstable/host"
	"bge.invalid/engine/unstable/table"
	"bge.invalid/engine/unstable/transport"
	"bge.invalid/engine/wire"
)

func TestHostParity(t *testing.T) {
	data, err := os.ReadFile("../../contracts/v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct{ Name, Input, Kind string }
	if err = json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	q := func(name string) wire.Request {
		for _, v := range vectors {
			if v.Name == name {
				request, err := wire.DecodeRequest([]byte(v.Input))
				if err != nil {
					t.Fatal(err)
				}
				return request
			}
		}
		t.Fatal("missing vector", name)
		return wire.Request{}
	}
	dir := t.TempDir()
	open := func() (*host.Server, transport.Handler) {
		s, err := host.Open(t.Context(), dir, demo.Factory())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if s.Close() != nil {
				t.Error("close")
			}
		})
		grant, code := s.Grant(table.Binding{Role: table.Principal, Seat: "A", Match: "m1", Create: true}, time.Minute)
		if code != "" {
			t.Fatal(code)
		}
		return s, s.Handler(grant)
	}
	server, handle := open()
	m, first := gametest.Start(t, demo.Factory(), q("new"), gametest.CheckpointEvery(1))
	compare := func(req wire.Request, got wire.Response) {
		t.Helper()
		want := handle(t.Context(), req)
		if !bytes.Equal(gametest.Canonical(t, got), gametest.Canonical(t, want)) {
			t.Fatalf("%s parity: %v versus %v", req.Cmd, got.Reject, want.Reject)
		}
	}
	compare(q("new"), first)
	send := func(req wire.Request) { t.Helper(); compare(req, m.Do(req)) }
	for _, cmd := range []string{"new", "view", "expand", "preview", "view"} {
		send(q(cmd))
	}
	wait := q("view")
	wait.Cmd = "wait"
	wait.Timeout = 1
	send(wait)
	invalid := q("commit")
	invalid.Action.Path = append(invalid.Action.Path, wire.Step{Name: "extra", IDs: []string{"finish"}})
	invalid.CommandID = "negative_commit_01"
	send(invalid)
	reuse := q("commit")
	reuse.CommandID = invalid.CommandID
	send(reuse)
	send(q("commit"))
	restart := func() {
		if server.Close() != nil {
			t.Fatal("close")
		}
		server, handle = open()
	}
	stale := q("commit")
	stale.CommandID = "another_finish_002"
	for _, recover := range []func() *gametest.Match{m.Restart, m.RestartFromCheckpoint} {
		m = recover()
		restart()
		send(invalid)
		send(reuse)
		send(stale)
		send(wait)
		for _, cmd := range []string{"new", "commit", "log", "view", "expand", "preview"} {
			send(q(cmd))
		}
	}
	if m.Journal().Records() != 3 || m.Journal().Len() != 2 {
		t.Fatal("retry accounting")
	}
	to := int64(1)
	undo := wire.Request{V: 1, Cmd: "undo", Match: "m1", Seat: "A", Basis: "ctl.undo@2", To: &to, CommandID: "gametest_undo_001"}
	compare(undo, m.Must(m.Do(undo)))
	m = m.Restart()
	restart()
	send(undo)
	send(q("view"))
	send(q("log"))
	if m.Journal().UndoFloor(2) != 3 || len(m.Prompts("A")) != 1 {
		t.Fatal("undo recovery")
	}
}
