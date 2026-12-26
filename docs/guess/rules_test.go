package main

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"bge.invalid/engine/gametest"
	"bge.invalid/engine/wire"
)

// Expand sorts these enum choices by ID. Exercise every pick and guess.
var duelMarks = []string{"moon", "sun"}

func choose(t *testing.T, m *gametest.Match, seat, mark, stop string) wire.Request {
	t.Helper()
	p := m.Prompts(seat)[0]
	basis := fmt.Sprintf("%s@%d", p.ID, p.Ver)
	var ids []string
	var path wire.Path
	for _, opt := range m.Expand(seat, basis, nil).Options {
		id := opt.Path[0].IDs[0]
		ids = append(ids, id)
		if id == mark {
			path = opt.Path
		}
	}
	if !slices.Equal(ids, duelMarks) || path == nil {
		t.Fatalf("choosing %q from %v, expected IDs %v", mark, ids, duelMarks)
	}
	q := wire.Request{V: 1, Cmd: "preview", Match: "test", Seat: seat, Basis: basis,
		Action: &wire.Action{Kind: mark, Path: path}}
	d := m.Must(m.Do(q)).Data.(wire.PreviewData)
	if d.Stop == nil || d.Stop.Reason != stop || len(d.Events) != 0 {
		t.Fatal("wrong preview boundary")
	}
	q.Cmd = "commit"
	q.CommandID = "guess_command_001_" + seat
	return q
}

func TestDuel(t *testing.T) {
	for _, guess := range duelMarks {
		t.Run(guess, func(t *testing.T) { testGuess(t, guess) })
	}
}

func testGuess(t *testing.T, guess string) {
	var first []byte
	for _, mark := range duelMarks {
		m := gametest.New(t, factory(), config())
		pick := choose(t, m, "A", mark, "other-seat")
		r := m.Must(m.Do(pick))
		m = m.Restart()
		retry := m.Must(m.Do(pick))
		if !retry.Replayed || !reflect.DeepEqual(retry.Receipt, r.Receipt) || m.Journal().Len() != 2 {
			t.Fatal("retry changed the match")
		}
		changed := pick
		changed.Basis = "p99@1"
		if x := m.Do(changed); x.Reject == nil || x.Reject.Code != "ID_REUSE" {
			t.Fatal("altered retry accepted")
		}
		if m.View("A").Panels[0].Props["value"] != mark {
			t.Fatal("owner lost mark")
		}
		view := m.Must(m.Do(wire.Request{V: 1, Cmd: "view", Seat: "B", Match: "test"}))
		if len(m.View("B").Panels) != 0 {
			t.Fatal("early disclosure")
		}
		if x := m.Do(wire.Request{V: 1, Cmd: "view", Seat: "C", Match: "test"}); x.Reject == nil || x.Reject.Code != "NOT_YOURS" {
			t.Fatal("accepted a viewer outside the roster")
		}
		q := choose(t, m, "B", guess, "hidden")
		bad := q
		bad.CommandID = "guess_invalid_001"
		bad.Action = &wire.Action{Kind: "comet", Path: wire.Path{{Name: "kind", IDs: []string{"comet"}}}}
		denial := m.Do(bad)
		if denial.OK || denial.Reject == nil || len(denial.Reject.RuleRef) == 0 {
			t.Fatal("expected cited rejection")
		}
		preview := q
		preview.Cmd, preview.CommandID = "preview", ""
		log := m.Must(m.Do(wire.Request{V: 1, Cmd: "log", Match: "test", Seat: "B"}))
		history := log.Data.(wire.LogData).Events
		if len(history) != 2 || history[0].Event.Kind != "created" || history[1].Event.Kind != "changed" {
			t.Fatal("expected only creation and handoff notices")
		}
		for _, entry := range history {
			if len(entry.Event.Fields) != 0 || !slices.Equal(entry.Event.RuleRef, wire.Refs{"BGE:wire#control"}) {
				t.Fatal("unexpected disclosure in B's log")
			}
		}
		visible, err := wire.Canonical([]any{view, log, m.Expand("B", q.Basis, nil), denial, m.Must(m.Do(preview))})
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = visible
		} else if !reflect.DeepEqual(first, visible) {
			t.Fatal("B can distinguish the marks")
		}
		result := m.Must(m.Do(q))
		m = m.Restart()
		if retry := m.Must(m.Do(q)); !retry.Replayed || !reflect.DeepEqual(retry.Receipt, result.Receipt) || m.Journal().Len() != 3 {
			t.Fatal("guess retry changed the match")
		}
		want := "miss"
		if guess == mark {
			want = "hit"
		}
		for _, seat := range config().Seats {
			j := m.Journal()
			events := j.Events(j.Len()-1, seat)
			if len(m.Prompts(seat)) != 0 || len(events) != 1 || events[0].Kind != want || len(events[0].Fields) != 0 {
				t.Fatal("wrong outcome")
			}
		}
	}
}
