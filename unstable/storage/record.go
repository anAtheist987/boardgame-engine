package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

// Request and Result are mandatory on disk. Only canonicalUnsigned omits them
// from a temporary copy after both wire decoders have accepted them.
type line struct {
	Kind          string          `json:"kind"`
	Prev          *string         `json:"prev"`
	Request       json.RawMessage `json:"request,omitempty"`
	RequestDigest string          `json:"requestDigest"`
	Result        json.RawMessage `json:"result,omitempty"`
	Genesis       *Genesis        `json:"genesis,omitempty"`
	Step          *Step           `json:"step,omitempty"`
	Checksum      string          `json:"checksum,omitempty"`
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

const digestLen = len("sha256:") + 2*sha256.Size

// The journal grammar accepts only lowercase hexadecimal. Check each byte
// directly so loading two digests per prefix row needs no round trip.
var lowerHex = func() (valid [256]bool) {
	for _, c := range "0123456789abcdef" {
		valid[c] = true
	}
	return
}()

func validDigest(s string) bool {
	body, ok := strings.CutPrefix(s, "sha256:")
	if !ok || len(s) != digestLen {
		return false
	}
	for i := 0; i < len(body); i++ {
		if !lowerHex[body[i]] {
			return false
		}
	}
	return true
}

func kind(r Record) string {
	if !r.Result.OK {
		return "reject"
	}
	if r.Request.Cmd == "new" {
		return "create"
	}
	return "commit"
}

func encode(r Record, prev string) ([]byte, error) {
	d := line{Kind: kind(r), Genesis: r.Genesis, Step: r.Step}
	if prev != "" {
		d.Prev = &prev
	}
	var err error
	if d.Request, err = wire.Canonical(r.Request); err != nil {
		return nil, ErrInvalid
	}
	if d.Result, err = wire.Canonical(r.Result); err != nil {
		return nil, ErrInvalid
	}
	d.RequestDigest = digest(d.Request)
	if d.Checksum, err = wire.Digest(d); err != nil {
		return nil, ErrInvalid
	}
	return wire.Canonical(d)
}

func decode(b []byte) (line, Record, error) {
	var p lineDecoder
	return p.decode(b)
}

// One decoder per batch worker. Give it only one packet at a time and
// require exact consumption before reuse. Discard it on the first error.
type lineDecoder struct {
	reader bytes.Reader
	dec    *json.Decoder
}

func (p *lineDecoder) decode(b []byte) (line, Record, error) {
	var d line
	var r Record
	if p.dec == nil {
		p.dec = json.NewDecoder(&p.reader)
		p.dec.UseNumber()
	}
	p.reader.Reset(b)
	start := p.dec.InputOffset()
	if p.dec.Decode(&d) != nil || p.dec.InputOffset()-start != int64(len(b)) {
		return d, r, ErrStore
	}
	if d.Step != nil {
		for _, batch := range d.Step.Batches {
			for _, ev := range batch {
				for k, v := range ev.Fields {
					if n, ok := v.(json.Number); ok {
						x, err := n.Int64()
						if err != nil {
							return d, r, ErrStore
						}
						ev.Fields[k] = x
					}
				}
			}
		}
	}
	if digest(d.Request) != d.RequestDigest {
		return d, r, ErrStore
	}
	var err error
	r.Genesis, r.Step = d.Genesis, d.Step
	if r.Request, err = wire.DecodeRequest(d.Request); err != nil {
		return d, r, ErrStore
	}
	if r.Result, err = wire.DecodeResponse(d.Result); err != nil || d.Kind != kind(r) {
		return d, r, ErrStore
	}
	// Check the exact leading checksum member and every remaining byte.
	unsigned, err := canonicalUnsigned(d)
	if err != nil || d.Checksum != digest(unsigned) {
		return d, r, ErrStore
	}
	rest, ok := bytes.CutPrefix(b, []byte(`{"checksum":"`+d.Checksum+`",`))
	if !ok || !bytes.Equal(rest, unsigned[1:]) {
		return d, r, ErrStore
	}
	return d, r, nil
}

// Both wire decoders have already checked JSON syntax, Unicode, duplicate
// names and integer spelling/range. For unescaped strings we only need to
// check compactness and byte order of object names. Fall back to the full
// encoder for escapes or nesting beyond the small local stack.
func plainOrdered(b []byte) bool {
	if bytes.IndexByte(b, '\\') >= 0 {
		return false
	}
	var keys [16][]byte
	depth := 0
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case ' ', '\t', '\n', '\r':
			return false
		case '{', '[':
			depth++
			if depth == len(keys) {
				return false
			}
			keys[depth] = nil
		case '}', ']':
			if depth == 0 {
				return false
			}
			depth--
		case '"':
			start := i + 1
			n := bytes.IndexByte(b[start:], '"')
			if n < 0 {
				return false
			}
			i = start + n
			if i+1 < len(b) && b[i+1] == ':' {
				key := b[start:i]
				if prior := keys[depth]; prior != nil && bytes.Compare(prior, key) >= 0 {
					return false
				}
				keys[depth] = key
			}
		}
	}
	return depth == 0
}

// Call only after verifying both wire members and the request digest.
func canonicalUnsigned(d line) ([]byte, error) {
	d.Checksum = ""
	if !plainOrdered(d.Request) || !plainOrdered(d.Result) {
		return wire.Canonical(d)
	}
	// Keep the private fields at their original canon-v1 nesting depth.
	// request and result sort immediately around the required requestDigest.
	req, res := d.Request, d.Result
	d.Request, d.Result = nil, nil
	envelope, err := wire.Canonical(d)
	if err != nil {
		return nil, err
	}
	member := []byte(`,"requestDigest":"` + d.RequestDigest + `"`)
	before, after, ok := bytes.Cut(envelope, member)
	if !ok {
		return nil, ErrStore
	}
	return bytes.Join([][]byte{before, []byte(`,"request":`), req, member, []byte(`,"result":`), res, after}, nil), nil
}

func (s *Store) validate(r Record) error {
	if err := validateStep(r.Step); err != nil {
		return err
	}
	return s.validateHistory(r)
}

// Batch workers can check private step material independently. Append runs
// this after prior, preserving duplicate and ID reuse error precedence.
func validateStep(step *Step) error {
	if step == nil {
		return nil
	}
	if !validDigest(step.StateHash) || !validFacts(step.Facts) {
		return ErrInvalid
	}
	for _, raw := range []json.RawMessage{step.Random, step.Issued, step.Projections} {
		if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
			return ErrInvalid
		}
	}
	return nil
}

func (s *Store) validateHistory(r Record) error {
	q, reply, step := r.Request, r.Result, r.Step
	if !q.IsWrite() || q.Cmd == "table" || q.Match != s.match || reply.Replayed {
		return ErrInvalid
	}
	if !reply.OK {
		if (s.seq == 0) != (q.Cmd == "new") || r.Genesis != nil || step != nil || reply.ExitCode() != wire.ExitRejected {
			return ErrInvalid
		}
		switch reply.Reject.Code {
		case "ID_REUSE", "EXISTS", "LEASE_HELD", "ORDER_BLOCKED", "CONFIRM_REQUIRED", "UNSUPPORTED", "BAD_CURSOR", "UNKNOWN_REF":
			return ErrInvalid
		}
		return nil
	}
	if step == nil || step.Seq != s.seq+1 ||
		step.UndoFloor < 1 || (step.UndoFloor != s.floor && step.UndoFloor != step.Seq) {
		return ErrInvalid
	}
	if q.Cmd == "new" {
		if s.seq != 0 || r.Genesis == nil {
			return ErrInvalid
		}
		p := r.Genesis.Pins
		cfg, err := wire.Digest(q.Config)
		if err != nil || p.Config != cfg || p.Game != q.Game || p.GameBuild == "" || p.ProviderBuild == "" || p.Data == "" || p.Index == "" || p.Ledger == "" {
			return ErrInvalid
		}
		if p.Storage != StorageVersion || p.Canon != CanonVersion || p.RNG != RNGVersion {
			return ErrPinned
		}
		for _, seat := range q.Config.Seats {
			if len(step.Batches[seat]) == 0 {
				return ErrInvalid
			}
		}
		if _, ok := reply.Data.(wire.ViewData); !ok {
			return ErrInvalid
		}
	} else {
		if s.seq == 0 || r.Genesis != nil {
			return ErrInvalid
		}
		if (q.Cmd == "undo" || q.Action != nil && q.Action.Kind == "amend") && step.UndoFloor != step.Seq {
			return ErrInvalid
		}
	}
	for seat, batch := range step.Batches {
		if !wire.ValidID(seat) || len(batch) == 0 || s.events(seat)+int64(len(batch)) > wire.MaxInt {
			return ErrInvalid
		}
		for _, ev := range batch {
			if !wire.ValidID(ev.Kind) || (ev.Source != "engine" && ev.Source != "referee") || len(ev.RuleRef) == 0 || !wire.ValidFields(ev.Fields) {
				return ErrInvalid
			}
			for i, ref := range ev.RuleRef {
				if !wire.ValidRef(ref) || slices.Contains(ev.RuleRef[:i], ref) {
					return ErrInvalid
				}
			}
		}
	}
	batch := step.Batches[q.Seat]
	rev, first := int64(len(s.rows[q.Seat]))+1, s.events(q.Seat)+1
	receipt := reply.Receipt
	if len(batch) == 0 || receipt == nil || receipt.CommandID != q.CommandID || receipt.Rev != rev ||
		receipt.Events != [2]int64{first, first + int64(len(batch)) - 1} {
		return ErrInvalid
	}
	if q.Cmd != "new" {
		data, ok := reply.Data.(wire.WriteData)
		if !ok || len(data.Events) != len(batch) {
			return ErrInvalid
		}
		for i, event := range data.Events {
			// Both decoders produce only string, bool and int64 field values.
			a, b := event.Event, batch[i]
			if a.Kind != b.Kind || a.Source != b.Source || !slices.Equal(a.RuleRef, b.RuleRef) ||
				!maps.Equal(a.Fields, b.Fields) || event.Rev != rev || event.EventID != first+int64(i) {
				return ErrInvalid
			}
		}
	}
	return nil
}
