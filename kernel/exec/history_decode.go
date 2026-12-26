package exec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

// Read only the exact canon-v1 projection grammar. Fixed member order,
// strictly increasing map keys, checked ASCII tokens and canonical scalars
// let us hash the original bytes without re-encoding the decoded batch.
type historyReader string

func (r *historyReader) take(token string) {
	require(strings.HasPrefix(string(*r), token), "unexpected history token")
	*r = (*r)[len(token):]
}

func (r *historyReader) more(n int, end byte) bool {
	require(len(*r) > 0, "truncated history collection")
	if (*r)[0] == end {
		*r = (*r)[1:]
		return false
	}
	if n > 0 {
		r.take(",")
	}
	return true
}

func (r *historyReader) text() string {
	r.take(`"`)
	end := strings.IndexByte(string(*r), '"')
	require(end >= 0, "unterminated history string")
	s := string((*r)[:end])
	*r = (*r)[end+1:]
	return s
}

// Framing only. For the head object and escaped strings, let encoding/json
// decode exactly the framed value and require its canonical spelling.
func (r *historyReader) value(dst any) {
	start := *r
	depth, quoted := 0, false
	for i := 0; i < len(start); i++ {
		if quoted {
			switch start[i] {
			case '\\':
				i++
				continue
			case '"':
				quoted = false
			}
		} else {
			switch start[i] {
			case '"':
				quoted = true
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
		if !quoted && depth == 0 {
			raw := start[:i+1]
			require(json.Unmarshal([]byte(raw), dst) == nil && string(raw) == string(canonical(dst)), "noncanonical history value")
			*r = start[i+1:]
			return
		}
	}
	panic("truncated checkpoint value")
}

// A nil destination checks the same grammar without boxing scalars.
func (r *historyReader) field(fields wire.Fields, key string) {
	require(len(*r) > 0, "missing history scalar")
	switch (*r)[0] {
	case '"':
		start := *r
		s := r.text()
		if !plainHistoryString(s) {
			*r = start
			var escaped string
			r.value(&escaped)
			s = escaped
		}
		if fields != nil {
			fields[key] = s
		}
	case 't', 'f':
		b := (*r)[0] == 't'
		r.take(strconv.FormatBool(b))
		if fields != nil {
			fields[key] = b
		}
	default:
		end := strings.IndexAny(string(*r), ",}")
		require(end > 0, "empty history integer")
		token := string((*r)[:end])
		n, err := strconv.ParseInt(token, 10, 64)
		require(err == nil && n >= -wire.MaxInt && n <= wire.MaxInt && strconv.FormatInt(n, 10) == token, "invalid history integer")
		*r = (*r)[end:]
		if fields != nil {
			fields[key] = n
		}
	}
}

func (r *historyReader) controls(decode bool) (out []wire.Control) {
	for i := 0; r.more(i, ']'); i++ {
		r.take(`{"basis":`)
		basis := r.text()
		r.take(`,"kind":`)
		c := wire.Control{Basis: basis, Kind: r.text()}
		require(wire.ValidBasis(c.Basis) && wire.ValidID(c.Kind), "invalid history control")
		r.take("}")
		if decode {
			out = append(out, c)
		}
	}
	return out
}

func (r *historyReader) events(decode bool) (out []wire.VisibleEvent, n int) {
	for r.more(n, ']') {
		v := r.event(decode)
		if decode {
			out = append(out, v)
		}
		n++
	}
	require(n > 0, "empty event batch")
	return out, n
}

func (r *historyReader) event(decode bool) (v wire.VisibleEvent) {
	r.take(`{"fields":{`)
	if decode {
		v.Fields = wire.Fields{}
	}
	last := ""
	for i := 0; r.more(i, '}'); i++ {
		key := r.text()
		require(key > last && wire.ValidID(key), "invalid or unordered event field")
		last = key
		r.take(":")
		r.field(v.Fields, key)
	}
	r.take(`,"kind":`)
	v.Kind = r.text()
	require(wire.ValidID(v.Kind), "invalid event kind")
	r.take(`,"ruleRef":[`)
	for i := 0; r.more(i, ']'); i++ {
		ref := r.text()
		require(wire.ValidRef(ref), "invalid event rule reference")
		if decode {
			v.RuleRef = append(v.RuleRef, ref)
		}
	}
	r.take(`,"source":`)
	v.Source = r.text()
	require(v.Source == "engine" || v.Source == "referee", "invalid event source")
	r.take("}")
	return v
}

func (cp *checkpoint) readHead(payload []byte) historyReader {
	// Own the input. All later slices refer to this immutable copy.
	r := historyReader(payload)
	r.take(cp.prefix())
	r.value(&cp.Head)
	r.take(`,"Log":[`)
	return r
}

// Row.Offset indexes one immutable pair of seat arrays in either a
// restored or a newly confirmed batch. Byte positions are relative to
// their own packet. No event map or provider slice is retained.
type archive struct {
	log   []string
	index []rowStart
	size  int
}
type rowStart struct{ packet, controls, events int }
type seatRow struct {
	seat  string
	start rowStart
	count int
}

func (a archive) controls(offset int64) []wire.Control {
	pos := a.index[offset]
	r := historyReader(a.log[pos.packet][pos.controls:])
	return r.controls(true)
}

func (a archive) events(offset int64) []wire.VisibleEvent {
	pos := a.index[offset]
	r := historyReader(a.log[pos.packet][pos.events:])
	events, _ := r.events(true)
	return events
}

func (a *archive) add(packet string, positions []seatRow, rows map[string]Progress, seq int64) {
	for _, item := range positions {
		prev := rows[item.seat]
		rows[item.seat] = append(prev, Row{Offset: int64(len(a.index)), Seq: seq, Events: prev.Count() + int64(item.count)})
		item.start.packet = len(a.log)
		a.index = append(a.index, item.start)
	}
	a.log = append(a.log, packet)
	a.size += len(packet)
}

// Walk one canonical batch. Both objects must name the same seats in
// strict key order. Before a live proposal leaves Prepare, check that
// its bytes can be read back by the same grammar used during recovery.
func (r *historyReader) batch(books map[string]Issuer, positions []seatRow, last map[string][]wire.VisibleEvent) []seatRow {
	size := len(*r)
	r.take(`{"Controls":{`)
	for r.more(len(positions), '}') {
		s := r.text()
		_, member := books[s]
		require(member && wire.ValidID(s) && (len(positions) == 0 || s > positions[len(positions)-1].seat), "invalid or unordered batch seat")
		r.take(":[")
		positions = append(positions, seatRow{seat: s, start: rowStart{controls: size - len(*r)}})
		r.controls(false)
	}
	require(len(positions) > 0, "no projected batch recipients")
	r.take(`,"Events":{`)
	var checked string
	var count int
	for i, item := range positions {
		if i != 0 {
			r.take(",")
		}
		require(r.text() == item.seat, "history controls and events disagree on seat")
		r.take(":[")
		start := *r
		// Identical broadcasts through the closing bracket share one
		// grammar check. Every copy remains in the chain.
		switch {
		case last != nil:
			last[item.seat], count = r.events(true)
		case checked != "" && strings.HasPrefix(string(*r), checked):
			*r = (*r)[len(checked):]
		default:
			_, count = r.events(false)
			checked = string(start[:len(start)-len(*r)])
		}
		positions[i].start.events = size - len(start)
		positions[i].count = count
	}
	r.take("}}")
	return positions
}

// Equivalent to wire.Digest of the canonical {Batch, Previous} pair.
// Previous is empty at genesis and otherwise a verified lowercase digest.
type historyChain struct{ previous, buf []byte }

func (c *historyChain) extend(packet string) {
	b := append(c.buf[:0], `{"Batch":`...)
	b = append(b, packet...)
	b = append(b, `,"Previous":"`...)
	b = append(b, c.previous...)
	c.buf = append(b, '"', '}')
	sum := sha256.Sum256(c.buf)
	c.previous = hex.AppendEncode(append(c.previous[:0], "sha256:"...), sum[:])
}

func (cp checkpoint) readHistory(r historyReader, rows map[string]Progress) (archive, map[string][]wire.VisibleEvent) {
	// Bound reservations by supplied bytes even on a bad sequence.
	estimate := len(r) / 128
	a := archive{index: make([]rowStart, 0, estimate), log: make([]string, 0, min(cp.Head.Seq, int64(estimate)))}
	var positions []seatRow
	var last map[string][]wire.VisibleEvent
	var link historyChain
	for i := range cp.Head.Seq {
		if i > 0 {
			r.take(",")
		}
		if i+1 == cp.Head.Seq {
			last = map[string][]wire.VisibleEvent{}
		}
		start := r
		positions = r.batch(cp.Head.Books, positions[:0], last)
		if i == 0 {
			for _, item := range positions {
				rows[item.seat] = make(Progress, 0, min(cp.Head.Seq, int64(estimate/len(positions))))
			}
		}
		packet := string(start[:len(start)-len(r)])
		link.extend(packet)
		a.add(packet, positions, rows, i+1)
	}
	r.take(cp.suffix())
	require(len(r) == 0 && string(link.previous) == cp.Head.History, "history chain does not match checkpoint")
	return a, last
}
