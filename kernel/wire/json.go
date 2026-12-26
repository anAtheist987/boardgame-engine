package wire

import (
	"bytes"
	"encoding/json"
	"strconv"
	"unicode/utf8"
)

// encoding/json silently repairs invalid UTF-8 and unpaired UTF-16 escapes.
// Check both before tokenization, skipping escaped backslashes as a unit.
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
		lo, err := strconv.ParseUint(string(b[i+3:i+7]), 16, 16)
		if err != nil || lo < 0xdc00 || lo > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}

type object = map[string]any

// DecodeFactBody decodes a private typed fact without rounding dynamic
// numbers. FactKind checks the exact canonical bytes and envelope separately.
func DecodeFactBody[B any](data []byte) (B, error) {
	var body B
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	d.UseNumber()
	if d.Decode(&body) != nil || d.InputOffset() != int64(len(data)) {
		var zero B
		return zero, invalid
	}
	return body, nil
}

func parse(b []byte) (any, error) {
	if !validUnicode(b) {
		return nil, invalid
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	v, err := readValue(d, 0)
	if err != nil || len(bytes.Trim(b[d.InputOffset():], " \t\r\n")) != 0 {
		return nil, invalid
	}
	return v, nil
}

func integer(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < -MaxInt || n > MaxInt || strconv.FormatInt(n, 10) != s {
		return 0, invalid
	}
	return n, nil
}

// Read tokens so duplicate decoded names are never folded or overwritten.
func readValue(d *json.Decoder, depth int) (any, error) {
	if depth > 10000 {
		return nil, invalid
	}
	t, err := d.Token()
	if err != nil {
		return nil, invalid
	}
	switch v := t.(type) {
	case json.Number:
		return integer(string(v))
	case json.Delim:
		if v == '{' {
			m := object{}
			for d.More() {
				k, err := d.Token()
				name, ok := k.(string)
				if err != nil || !ok {
					return nil, invalid
				}
				if _, exists := m[name]; exists {
					return nil, invalid
				}
				m[name], err = readValue(d, depth+1)
				if err != nil {
					return nil, invalid
				}
			}
			if end, err := d.Token(); err == nil && end == json.Delim('}') {
				return m, nil
			}
		} else if v == '[' {
			a := []any{}
			for d.More() {
				el, err := readValue(d, depth+1)
				if err != nil {
					return nil, invalid
				}
				a = append(a, el)
			}
			if end, err := d.Token(); err == nil && end == json.Delim(']') {
				return a, nil
			}
		}
		return nil, invalid
	}
	return t, nil
}
