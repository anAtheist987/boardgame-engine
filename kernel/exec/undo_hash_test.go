package exec

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestUndoPrefixMatchesEntireFrontier(t *testing.T) {
	var e engine[string]
	states := []json.RawMessage{[]byte(`{"a":["]," ,{"b":1}]}`), []byte(`"quoted\\\"\u263a"`), []byte(`42`), []byte(`true`)}
	for i, s := range states {
		states[i] = canonical(s)
	}
	for i := range 160 {
		h := frontier{Seq: e.head.Seq + 1, Floor: e.head.Floor, State: states[i%len(states)], Amended: e.head.Amended}
		extend := i != 0 && i != 95 && i != 135
		if !extend {
			h.Floor = h.Seq
			h.Amended = i >= 135
		} else {
			h.Back = append(slices.Clone(e.head.Back), e.head.State)
		}
		if i == 25 {
			e.undo = restoredPrefix(e.head)
		}
		missing := i == 30 || i == 32 || i == 34
		if missing {
			switch i {
			case 30:
				e.undo.seq--
			case 32:
				e.undo.count++
			case 34:
				e.undo.state = []byte("bad")
			}
		}
		got, memo := e.proposalHash(h, extend)
		if got != e.hash(h) || (len(memo.state) > 0) != extend {
			t.Fatalf("digest or memo drift at %d", i)
		}
		if extend {
			alt := h
			alt.History = "discard"
			other, _ := e.proposalHash(alt, true)
			if other == got || other != e.hash(alt) {
				t.Fatal("proposal alias or unchecked suffix")
			}
		}
		e.head, e.undo = h, memo
	}
	if len(e.undo.state) == 0 {
		t.Fatal("no memo")
	}
}
