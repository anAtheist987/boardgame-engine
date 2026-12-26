package paired

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"

	"bge.invalid/engine/gate/evidence"
)

// The v1 journal stays byte-for-byte identical after inflation. Only the
// segment and individual records need contiguous buffers. Bound the gzip
// member, its entire expansion (including framing), and each decode.
const maxPayload = 256 << 20

type auditLimits struct{ compact, expanded, record, segment, rows int }

var auditBounds = auditLimits{maxPayload, 1 << 30, 16 << 20, maxPayload, rowLimit}

type limitedWriter struct {
	dst  io.Writer
	left int
}

func (w *limitedWriter) Write(b []byte) (int, error) {
	if len(b) > w.left {
		return 0, refused
	}
	w.left -= len(b)
	return w.dst.Write(b)
}

// Emit the same compact JSON as json.Marshal(audit), one row at a time.
// The first pass computes journal.Pack's body hash before gzip needs it.
func (p audit) body(dst io.Writer, segment []byte, lim auditLimits) error {
	if len(segment) > lim.segment {
		return refused
	}
	out := limitedWriter{dst, lim.expanded - 65}
	put := func(b []byte) bool {
		if len(b) > lim.record {
			return false
		}
		_, err := out.Write(b)
		return err == nil
	}
	unit := func(u *evidence.Unit) bool {
		if u == nil || u.Rows == nil {
			return put(bytesOf(u))
		}
		if len(u.Rows) > lim.rows {
			return false
		}
		meta := *u
		meta.Rows = nil
		prefix, ok := bytes.CutSuffix(bytesOf(meta), []byte("null}"))
		if !ok || !put(prefix) || !put([]byte("[")) {
			return false
		}
		for i, r := range u.Rows {
			if i != 0 && !put([]byte(",")) {
				return false
			}
			if !put(bytesOf(r)) {
				return false
			}
		}
		return put([]byte("]}"))
	}
	if !put([]byte(`{"Input":`)) || !put(bytesOf(p.Input)) ||
		!put([]byte(`,"Walk":`)) || !unit(&p.Walk) ||
		!put([]byte(`,"Privacy":`)) || !unit(p.Privacy) || !put([]byte("}\n")) {
		return refused
	}
	_, err := out.Write(segment)
	return err
}

func (p audit) pack(segment []byte) ([]byte, error) {
	return p.compress(segment, auditBounds)
}

func (p audit) compress(segment []byte, lim auditLimits) ([]byte, error) {
	h := sha256.New()
	if p.body(h, segment, lim) != nil {
		return nil, refused
	}
	var buf bytes.Buffer
	z := gzip.NewWriter(&limitedWriter{&buf, lim.compact})
	if _, err := fmt.Fprintf(z, "%x\n", h.Sum(nil)); err != nil || p.body(z, segment, lim) != nil || z.Close() != nil {
		return nil, refused
	}
	return buf.Bytes(), nil
}

// Do not decode an untrusted array or object of arbitrary size in one call.
// The window includes bytes the decoder read ahead on its previous call.
type auditReader struct {
	dec    *json.Decoder
	window *io.LimitedReader
	lim    auditLimits
	offset int64
}

func (r *auditReader) resetWindow() {
	// Replenish only bytes actually consumed, including any delimiter.
	next := r.dec.InputOffset()
	r.window.N += next - r.offset
	r.offset = next
}

func (r *auditReader) token(want any) bool {
	r.resetWindow()
	v, err := r.dec.Token()
	return err == nil && v == want
}

func (r *auditReader) value(v any) bool {
	r.resetWindow()
	before := r.dec.InputOffset()
	return r.dec.Decode(v) == nil && r.dec.InputOffset()-before <= int64(r.lim.record)+1
}

func (r *auditReader) unit(u *evidence.Unit) bool {
	if !r.token("Reason") || !r.value(&u.Reason) ||
		!r.token("Decisions") || !r.value(&u.Decisions) ||
		!r.token("Coverage") || !r.value(&u.Coverage) ||
		!r.token("Rows") {
		return false
	}
	r.resetWindow()
	start, err := r.dec.Token()
	if err != nil {
		return false
	}
	if start == json.Delim('[') {
		u.Rows = []evidence.Row{}
		for {
			r.resetWindow()
			if !r.dec.More() {
				break
			}
			var row evidence.Row
			if len(u.Rows) >= r.lim.rows || !r.value(&row) {
				return false
			}
			u.Rows = append(u.Rows, row)
		}
		if !r.token(json.Delim(']')) {
			return false
		}
	} else if start != nil {
		return false
	}
	return r.token(json.Delim('}'))
}

func (r *auditReader) metadata(p *audit) bool {
	if !r.token(json.Delim('{')) || !r.token("Input") || !r.value(&p.Input) ||
		!r.token("Walk") || !r.token(json.Delim('{')) || !r.unit(&p.Walk) ||
		!r.token("Privacy") {
		return false
	}
	r.resetWindow()
	start, err := r.dec.Token()
	if err != nil {
		return false
	}
	if start == json.Delim('{') {
		p.Privacy = new(evidence.Unit)
		if !r.unit(p.Privacy) {
			return false
		}
	} else if start != nil {
		return false
	}
	return r.token(json.Delim('}'))
}

func readAudit(b []byte, lim auditLimits) (audit, []byte, string, error) {
	if len(b) > lim.compact {
		return audit{}, nil, "", refused
	}
	src := bytes.NewReader(b)
	z, err := gzip.NewReader(src)
	if err != nil {
		return audit{}, nil, "", refused
	}
	defer z.Close()
	z.Multistream(false)
	expanded := &io.LimitedReader{R: z, N: int64(lim.expanded) + 1}
	frame := sha256.New()
	raw := io.TeeReader(expanded, frame)
	var head [65]byte
	if _, err := io.ReadFull(raw, head[:]); err != nil || head[64] != '\n' {
		return audit{}, nil, "", refused
	}
	bodyHash := sha256.New()
	body := io.TeeReader(raw, bodyHash)
	window := &io.LimitedReader{R: body, N: int64(lim.record) + 1}
	r := auditReader{dec: json.NewDecoder(window), window: window, lim: lim}
	var p audit
	if !r.metadata(&p) {
		return audit{}, nil, "", refused
	}
	// Buffered may already hold the LF and part of the segment. They have
	// passed through both hashes and must be consumed exactly once.
	tail := io.MultiReader(r.dec.Buffered(), body)
	rest, err := io.ReadAll(io.LimitReader(tail, int64(lim.segment)+2))
	if err != nil || expanded.N == 0 || src.Len() != 0 || len(rest) == 0 || rest[0] != '\n' || len(rest)-1 > lim.segment ||
		string(head[:64]) != fmt.Sprintf("%x", bodyHash.Sum(nil)) {
		return audit{}, nil, "", refused
	}
	// As in journal.Unpack, reject noncanonical JSON even when re-sealed.
	canonical := sha256.New()
	if p.body(canonical, rest[1:], lim) != nil || !bytes.Equal(canonical.Sum(nil), bodyHash.Sum(nil)) {
		return audit{}, nil, "", refused
	}
	return p, rest[1:], fmt.Sprintf("%x", frame.Sum(nil)), nil
}
