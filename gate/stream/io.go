package stream

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	hashpkg "hash"
	"io"
	"reflect"
)

// Read J's ordinary JSON object in one pass. Its samples array can precede
// metadata, so resume the same decoder after the final planned sample.
// Hash exactly the bytes read, including trailing whitespace.
type ManifestReader struct {
	decoder *json.Decoder
	sum     hashpkg.Hash
	meta    map[string]json.RawMessage
}

func (m *ManifestReader) Open(r io.Reader) bool {
	m.meta = make(map[string]json.RawMessage)
	m.sum = sha256.New()
	m.decoder = json.NewDecoder(io.TeeReader(r, m.sum))
	t, err := m.decoder.Token()
	return err == nil && t == json.Delim('{') && m.metadata(true)
}

func (m *ManifestReader) metadata(before bool) bool {
	d := m.decoder
	for d.More() {
		t, err := d.Token()
		k, ok := t.(string)
		if err != nil || !ok || m.meta[k] != nil {
			return false
		}
		if k == "samples" {
			m.meta[k] = json.RawMessage("[]")
			open, err := d.Token()
			return before && err == nil && open == json.Delim('[')
		}
		switch k {
		case "format", "game", "wireGame", "gitCommit", "goarch", "goos", "seedCount", "denominators":
			var raw json.RawMessage
			if d.Decode(&raw) != nil {
				return false
			}
			m.meta[k] = raw
		default:
			return false
		}
	}
	return !before
}

func (m *ManifestReader) Sample(dst *Terminal) bool {
	var raw json.RawMessage
	return m.decoder.More() && m.decoder.Decode(&raw) == nil && Decode(raw, dst)
}

func (m *ManifestReader) finish(dst *Manifest) bool {
	d := m.decoder
	close, err := d.Token()
	if err != nil || close != json.Delim(']') || !m.metadata(false) {
		return false
	}
	close, err = d.Token()
	if err != nil || close != json.Delim('}') {
		return false
	}
	_, err = d.Token()
	return err == io.EOF && Decode(encode(m.meta), dst)
}

type Peer struct {
	OS    string
	J     ManifestReader
	lines *bufio.Reader
}

func (s *Peer) line() []byte {
	b, err := s.lines.ReadSlice('\n')
	// Every permitted string consists solely of non-whitespace ASCII.
	if err != nil || len(b) < 3 || bytes.IndexAny(b[:len(b)-1], " \t\r") >= 0 {
		return nil
	}
	return b[:len(b)-1]
}

func (s *Peer) Open(p *Plan, planSHA string, j, lines io.Reader) string {
	s.lines = bufio.NewReaderSize(lines, 1<<20)
	var h Header
	switch {
	case !Decode(s.line(), &h):
		return "header"
	case h.OS != s.OS:
		return "os"
	case h.Double || !h.Test:
		return "build"
	case h.Plan != planSHA:
		return "plan"
	case h.Config != p.Config:
		return "config"
	case h.Policy != p.Policy.Digest:
		return "policy"
	case !reflect.DeepEqual(h, p.Header(s.OS, planSHA)):
		return "pins"
	case !s.J.Open(j):
		return "manifest"
	}
	return ""
}

func (s *Peer) start(i uint64, seed string) (Terminal, bool) {
	var start Start
	var sample Terminal
	ok := Decode(s.line(), &start) && start == (Start{"start", i, seed}) && s.J.Sample(&sample) &&
		sample.Index == i && hex64.MatchString(sample.Seed) && hash(sample.Seed) == seed
	return sample, ok
}

func (s *Peer) next(r *Row, e *End) bool {
	b := s.line()
	var tag struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(b, &tag) != nil {
		return false
	}
	switch tag.Type {
	case "end":
		return Decode(b, e) && e.Type == "end"
	case "row":
		return Decode(b, r) && r.Type == "row"
	}
	return false
}

func (s *Peer) Finish(p *Plan, total uint64) (Coverage, string) {
	var m Manifest
	n := uint64(len(p.Seeds))
	if !s.J.finish(&m) || m.Format != manifestVersion || m.SeedCount != n {
		return Coverage{}, "manifest"
	}
	if m.OS != s.OS {
		return Coverage{}, "os"
	}
	if m.Game != p.Game || m.WireGame != p.WireGame || m.Arch != p.Arch || m.GitCommit != p.Commit {
		return Coverage{}, "pins"
	}
	c := m.Denominators
	if c.Endpoints != n || c.Battle > n || (p.Mode == "full" && (c.Battle == 0 || c.Canary == 0 || c.Invalid == 0 ||
		c.Preview == 0 || c.Replay == 0 || c.Resample == 0 || c.Retry == 0)) {
		return c, "coverage"
	}
	var f Footer
	if !Decode(s.line(), &f) || f.Type != "footer" || f.Count != n || f.Rows != total {
		return c, "footer"
	}
	if f.Manifest != hex.EncodeToString(s.J.sum.Sum(nil)) {
		return c, "manifest"
	}
	if _, err := s.lines.ReadByte(); err != io.EOF {
		return c, "tail"
	}
	return c, ""
}
