package wire

import (
	"bytes"
	"reflect"
	"slices"
	"unicode/utf8"
)

// Recognize the compact grammar before falling back to the strict decoder.
// Success always copies into the output, even for a top-level RawMessage.
func (e encoder) raw(dst, packet []byte, depth int) ([]byte, error) {
	if depth > maxDepth {
		return nil, invalid
	}
	packet = bytes.Trim(packet, " \t\r\n")
	s := rawScanner{b: packet}
	if s.value(depth) && s.i == len(packet) {
		return append(dst, packet...), nil
	}
	if s.unordered {
		// Revisit compact, out-of-order objects on a private copy. Keep
		// spans only on this path. No in-place writes to the caller's bytes.
		out := append(dst, packet...)
		s = rawScanner{b: out[len(dst):], members: make([]rawMember, 0, 8)}
		if s.value(depth) && s.i == len(packet) {
			return out, nil
		}
	}
	v, err := parse(packet)
	if err != nil {
		return nil, invalid
	}
	return e.value(dst, reflect.ValueOf(v), depth)
}

func canonicalNumber(s string) bool {
	return len(s) > 0 && numberLen(s) == len(s)
}

// A nonzero prefix length is valid only at a token boundary. Stop before
// multiplying more than 16 decimal digits, so accumulation cannot overflow.
func numberLen[T string | []byte](s T) int {
	i := 0
	if s[0] == '0' {
		return 1
	}
	if s[0] == '-' {
		i++
		if len(s) == 1 || s[1] == '0' {
			return 0
		}
	}
	start := i
	var n int64
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		n = n*10 + int64(s[i]-'0')
		if n > MaxInt {
			return 0
		}
		i++
	}
	if i == start {
		return 0
	}
	return i
}

type rawScanner struct {
	b         []byte
	i         int
	unordered bool
	members   []rawMember
	scratch   []byte
}

type rawMember struct {
	key        []byte
	start, end int
}

// Child objects are already canonical and have kept their original lengths.
// Sort just this object's members, excluding its braces and delimiters.
func (s *rawScanner) reorder(first int) bool {
	m := s.members[first:]
	start := m[0].start
	slices.SortFunc(m, func(a, b rawMember) int { return bytes.Compare(a.key, b.key) })
	buf := s.scratch[:0]
	for i, field := range m {
		if i > 0 {
			if bytes.Equal(m[i-1].key, field.key) {
				return false
			}
			buf = append(buf, ',')
		}
		buf = append(buf, s.b[field.start:field.end]...)
	}
	copy(s.b[start:], buf)
	s.scratch = buf
	return true
}

func (s *rawScanner) take(c byte) bool {
	if s.i == len(s.b) || s.b[s.i] != c {
		return false
	}
	s.i++
	return true
}

func (s *rawScanner) literal(lit string) bool {
	if len(s.b)-s.i < len(lit) || string(s.b[s.i:s.i+len(lit)]) != lit {
		return false
	}
	s.i += len(lit)
	return true
}

// Each child in a parsed object or []any costs two levels (collection
// element plus interface). Empty collections have no such child.
func (s *rawScanner) value(depth int) bool {
	if depth > maxDepth || s.i == len(s.b) {
		return false
	}
	switch s.b[s.i] {
	case '"':
		s.i++
		return s.text(false) != nil
	case '{':
		s.i++
		if s.take('}') {
			return true
		}
		first := len(s.members)
		ordered := true
		var last []byte
		for {
			if !s.take('"') {
				return false
			}
			start := s.i
			key := s.text(true)
			if key == nil {
				return false
			}
			if last != nil && bytes.Compare(last, key) >= 0 {
				if s.members == nil {
					s.unordered = true
					return false
				}
				ordered = false
			}
			last = key
			if !s.take(':') || !s.value(depth+2) {
				return false
			}
			if s.members != nil {
				s.members = append(s.members, rawMember{key, start - 1, s.i})
			}
			if s.take('}') {
				if !ordered && !s.reorder(first) {
					return false
				}
				s.members = s.members[:first]
				return true
			}
			if !s.take(',') {
				return false
			}
		}
	case '[':
		s.i++
		if s.take(']') {
			return true
		}
		for {
			if !s.value(depth + 2) {
				return false
			}
			if s.take(']') {
				return true
			}
			if !s.take(',') {
				return false
			}
		}
	case 'n':
		return s.literal("null")
	case 't':
		return s.literal("true")
	case 'f':
		return s.literal("false")
	default:
		n := numberLen(s.b[s.i:])
		s.i += n
		return n != 0
	}
}

// Return a non-nil span on success, even for "". Compare object names
// by decoded bytes, allocating only for keys that contain escapes.
func (s *rawScanner) text(key bool) []byte {
	start := s.i
	var decoded []byte
	for i := s.i; i < len(s.b); i++ {
		c := s.b[i]
		switch {
		case c == '"':
			s.i = i + 1
			if decoded != nil {
				return append(decoded, s.b[start:i]...)
			}
			return s.b[start:i]
		case c < 32:
			return nil
		case c == '\\':
			if i+1 == len(s.b) {
				return nil
			}
			if key {
				decoded = append(decoded, s.b[start:i]...)
			}
			i++
			if s.b[i] == '"' || s.b[i] == '\\' {
				if key {
					decoded = append(decoded, s.b[i])
					start = i + 1
				}
				continue
			}
			if i+5 > len(s.b) || string(s.b[i:i+3]) != "u00" || s.b[i+3] < '0' || s.b[i+3] > '1' {
				return nil
			}
			h := s.b[i+4]
			switch {
			case h >= '0' && h <= '9':
				h -= '0'
			case h >= 'a' && h <= 'f':
				h = h - 'a' + 10
			default:
				return nil
			}
			if key {
				decoded = append(decoded, (s.b[i+3]-'0')*16+h)
				start = i + 5
			}
			i += 4
		case c >= utf8.RuneSelf:
			_, size := utf8.DecodeRune(s.b[i:])
			if size == 1 {
				return nil
			}
			i += size - 1
		}
	}
	return nil
}
