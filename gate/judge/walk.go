package judge

import (
	"bytes"
	"encoding/json"
)

type walkUnit struct {
	Reason    string
	Decisions int
	Coverage  map[string]int
	Rows      []row
}

// walkInput consumes only exact matches. The encoder appends LF to its
// output. Never trim a byte from the evidence itself.
type walkInput []byte

func (in *walkInput) take(b []byte) bool {
	rest, ok := bytes.CutPrefix(*in, b)
	if ok {
		*in = rest
	}
	return ok
}

func (in *walkInput) Write(b []byte) (int, error) {
	if !in.take(bytes.TrimSuffix(b, []byte{'\n'})) {
		return 0, corrupt
	}
	return len(b), nil
}

// Keep all decoded rows for the semantic checks, but compare the v1
// encoding one value at a time. Encoding the entire slice here would
// allocate another walk-sized buffer before a writer could see it.
func exactWalk(raw []byte, u *walkUnit) bool {
	if json.Unmarshal(raw, u) != nil {
		return false
	}
	in := walkInput(raw)
	enc := json.NewEncoder(&in)
	if !in.take([]byte(`{"Reason":`)) || enc.Encode(u.Reason) != nil ||
		!in.take([]byte(`,"Decisions":`)) || enc.Encode(u.Decisions) != nil ||
		!in.take([]byte(`,"Coverage":`)) || enc.Encode(u.Coverage) != nil ||
		!in.take([]byte(`,"Rows":`)) {
		return false
	}
	if u.Rows == nil {
		return bytes.Equal(in, []byte("null}"))
	}
	if !in.take([]byte{'['}) {
		return false
	}
	for i := range u.Rows {
		if i > 0 && !in.take([]byte{','}) {
			return false
		}
		if enc.Encode(&u.Rows[i]) != nil {
			return false
		}
	}
	return bytes.Equal(in, []byte("]}"))
}

// VerifyWalk applies the same semantic checks as Verify to one already
// authenticated, seeded paired unit. The controller supplies the exact frozen
// setup, creator and inventory. Only a complete pass is admissible.
func VerifyWalk(game, config, creator string, parts []Partition, raw []byte) (err error) {
	return verifyWalk(game, config, creator, parts, nil, false, raw)
}

// CheckDisclosureWalk verifies the recorded probes only. A successful
// check leaves disclosure and no-alternative evidence open for Review.
func CheckDisclosureWalk(game, config, creator string, parts []Partition, disclosures []string, raw []byte) error {
	if len(parts) == 0 {
		return corrupt
	}
	return verifyWalk(game, config, creator, parts, disclosures, true, raw)
}

func verifyWalk(game, config, creator string, parts []Partition, disclosures []string, review bool, raw []byte) (err error) {
	defer func() {
		if recover() != nil {
			err = corrupt
		}
	}()
	var u walkUnit
	if !exactWalk(raw, &u) || creator == "" {
		return corrupt
	}
	p := plan{Gate: "conformance", Configs: []string{config}, Tapes: []string{"seeded"}, Creators: map[int]string{0: creator}}
	p.Pins.Game = game
	p.review, p.disclosures = review, disclosures
	if len(parts) > 0 {
		p.Gate = "privacy"
		p.Partitions = parts
	}
	status, _ := evaluate(p, meta{Reason: u.Reason, Decisions: u.Decisions, Coverage: u.Coverage}, u.Rows)
	if status != "pass" || !frontiers(u.Rows, parts) {
		return corrupt
	}
	return nil
}

// Counts alone cannot distinguish a repeated checkpoint from a missing
// frontier. Tie each witness to the owner's ordinary view at that step of
// the marked walk and each final hash to the actual resampled world.
func frontiers(rows []row, parts []Partition) bool {
	type anchor struct {
		seat string
		seq  int64
	}
	owner := map[string]string{}
	for _, p := range parts {
		owner[p.Label] = p.Owner
	}
	views, worlds := map[anchor]string{}, map[anchor]string{}
	var seq, replay, restore int64
	for _, r := range rows {
		key := anchor{r.Seat, r.Seq}
		switch r.Kind {
		case "new", "write":
			seq = r.Seq
		case "replay":
			replay++
			if replay != seq || r.Seq != seq {
				return false
			}
		case "restore":
			restore++
			if restore != seq || r.Seq != seq || !digest(r.A) {
				return false
			}
		case "view":
			var q struct{ Seat string }
			if json.Unmarshal([]byte(r.Request), &q) != nil {
				return false
			}
			views[anchor{q.Seat, seq}] = hash([]byte(r.Reply))
		case "world":
			worlds[key] = r.B
		case "witness":
			who := owner[r.Label]
			if who == "" || who == r.Seat || r.A != views[anchor{who, r.Seq}] {
				return false
			}
		case "unchanged":
			if worlds[key] != r.A {
				return false
			}
		}
	}
	return seq == replay && seq == restore
}
