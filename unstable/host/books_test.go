package host

import (
	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/plugin"
	"testing"
)

func TestBookAdmission(t *testing.T) {
	books := []string{"OFFLINE"}
	s, err := OpenConfig(t.Context(), Config{Dir: t.TempDir(), Books: books})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	books[0] = "OTHER"
	for game, want := range map[string]string{"OFFLINE": "RULES_PINNED", "OTHER": "UNSUPPORTED"} {
		r := s.Public(t.Context(), wire.Request{V: 1, Cmd: "rule", Game: game, Ref: "rules#1"})
		if r.Reject == nil || r.Reject.Code != want {
			t.Errorf("%s: got %+v", game, r.Reject)
		}
	}
}

func TestRejectInvalidCatalog(t *testing.T) {
	for _, g := range []plugin.Game{{ID: "DEMO", Books: []string{"DEMO"}}, {ID: "OTHER", Load: demo.Game().Load}} {
		if _, err := GameConfig(demo.Game(), g); err != ErrRegistration {
			t.Error("accepted invalid catalog")
		}
	}
	s := openServer(t, t.TempDir())
	s.slot("m1")
	if err := s.Register(demo.Factory()); err != ErrRegistration || len(s.Games()) != 0 {
		t.Error("registered after first match access")
	}
}
