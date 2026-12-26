package trace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"unicode/utf8"
)

const maxInt = 1<<53 - 1

var (
	id          = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,95}$")
	commandID   = regexp.MustCompile("^[A-Za-z0-9_-]{16,64}$")
	digestID    = regexp.MustCompile("^sha256:[a-f0-9]{64}$")
	hex64       = regexp.MustCompile("^[a-f0-9]{64}$")
	commitID    = regexp.MustCompile("^[a-f0-9]{40}$")
	emptyDigest = digest([]byte("[]"))
	nullDigest  = digest([]byte("null"))
)

func fileHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func digest(b []byte) string { return "sha256:" + fileHash(b) }
func digests(values ...string) bool {
	for _, v := range values {
		if !digestID.MatchString(v) {
			return false
		}
	}
	return true
}

// encoding/json replaces unpaired UTF-16 escapes with U+FFFD. Check them
// before decoding, skipping escaped backslashes. Syntax is checked by Token.
func validUnicode(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for i := 0; i < len(b); i++ {
		if b[i] != '\\' {
			continue
		}
		i++
		if i >= len(b) || b[i] != 'u' {
			continue
		}
		if i+5 > len(b) {
			return false
		}
		n, err := strconv.ParseUint(string(b[i+1:i+5]), 16, 16)
		if err != nil {
			return false
		}
		i += 4
		if n < 0xd800 || n > 0xdfff {
			continue
		}
		if n >= 0xdc00 || i+7 > len(b) || b[i+1] != '\\' || b[i+2] != 'u' {
			return false
		}
		low, err := strconv.ParseUint(string(b[i+3:i+7]), 16, 16)
		if err != nil || low < 0xdc00 || low > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}

type object = map[string]any

func parse(b []byte, wire bool) (object, bool) {
	if !validUnicode(b) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	v, ok := value(dec, wire, 0)
	obj, isObject := v.(object)
	_, err := dec.Token()
	return obj, ok && isObject && err == io.EOF
}

func value(dec *json.Decoder, wire bool, depth int) (any, bool) {
	if depth > 10000 {
		return nil, false
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, false
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			m := object{}
			for dec.More() {
				k, err := dec.Token()
				key, ok := k.(string)
				if _, dup := m[key]; err != nil || !ok || dup {
					return nil, false
				}
				v, ok := value(dec, wire, depth+1)
				if !ok {
					return nil, false
				}
				m[key] = v
			}
			end, err := dec.Token()
			return m, err == nil && end == json.Delim('}')
		case '[':
			a := []any{}
			for dec.More() {
				v, ok := value(dec, wire, depth+1)
				if !ok {
					return nil, false
				}
				a = append(a, v)
			}
			end, err := dec.Token()
			return a, err == nil && end == json.Delim(']')
		}
		return nil, false
	case json.Number:
		n, err := t.Int64()
		return t, err == nil && t != "-0" && n <= maxInt && n >= -maxInt && (wire || n >= 0)
	case nil:
		return nil, wire
	}
	return tok, true
}

// Every field in the closed file/control schemas is mandatory. Compare
// decoded keys and values to the typed round trip to catch omitted zeroes,
// unknown fields, case folding and other implicit conversions.
func closed(b []byte, dst any) bool {
	m, ok := parse(b, false)
	if !ok || json.Unmarshal(b, dst) != nil {
		return false
	}
	typed, err := json.Marshal(dst)
	if err != nil {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(typed))
	dec.UseNumber()
	var expected object
	return dec.Decode(&expected) == nil && reflect.DeepEqual(m, expected)
}

func canonical(b []byte) (object, bool) {
	if len(b) > 1<<20 {
		return nil, false
	}
	m, ok := parse(b, true)
	return m, ok && bytes.Equal(b, appendCanon(nil, m))
}

func appendCanon(dst []byte, v any) []byte {
	switch x := v.(type) {
	case object:
		dst = append(dst, '{')
		for i, k := range slices.Sorted(maps.Keys(x)) {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = append(appendCanon(dst, k), ':')
			dst = appendCanon(dst, x[k])
		}
		return append(dst, '}')
	case []any:
		dst = append(dst, '[')
		for i, item := range x {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendCanon(dst, item)
		}
		return append(dst, ']')
	case string:
		const h = "0123456789abcdef"
		dst = append(dst, '"')
		for i := 0; i < len(x); i++ {
			c := x[i]
			switch {
			case c == '"' || c == '\\':
				dst = append(dst, '\\', c)
			case c < 32:
				dst = append(dst, '\\', 'u', '0', '0', h[c>>4], h[c&15])
			default:
				dst = append(dst, c)
			}
		}
		return append(dst, '"')
	case json.Number:
		return append(dst, x.String()...)
	case bool:
		return strconv.AppendBool(dst, x)
	default:
		return append(dst, "null"...)
	}
}
