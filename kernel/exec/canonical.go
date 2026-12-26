package exec

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"unicode/utf8"

	"bge.invalid/engine/kernel/wire"
)

// Recognize a small subset of canon-v1 without building a second object
// tree. json.Valid checks the grammar, including leading zeroes and string
// boundaries. Reject escapes, whitespace, non-integers, large numbers and
// deep nesting here. The full wire codec handles everything else.
func plainCanonical(b []byte) bool {
	if bytes.IndexByte(b, '\\') >= 0 || !utf8.Valid(b) || !json.Valid(b) {
		return false
	}
	var previous [64][]byte
	depth := 0
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case '{', '[':
			if depth == len(previous) {
				return false
			}
			previous[depth] = nil
			depth++
		case '}', ']':
			depth--
		case ':', ',':
		case '"':
			start := i + 1
			i = start + bytes.IndexByte(b[start:], '"')
			if i+1 < len(b) && b[i+1] == ':' {
				key := b[start:i]
				last := previous[depth-1]
				if last != nil && bytes.Compare(last, key) >= 0 {
					return false
				}
				previous[depth-1] = key
			}
		case 't', 'n':
			i += 3
		case 'f':
			i += 4
		case '-':
			if b[i+1] == '0' {
				return false
			}
		default:
			if b[i] < '0' || b[i] > '9' {
				return false
			}
			start := i
			for i+1 < len(b) && b[i+1] >= '0' && b[i+1] <= '9' {
				i++
			}
			if i-start >= 15 { // Shorter magnitudes always fit wire.Int.
				if n, err := strconv.ParseInt(string(b[start:i+1]), 10, 64); err != nil || n > wire.MaxInt {
					return false
				}
			}
		}
	}
	return true
}

func freezeJSON(b []byte) ([]byte, error) {
	if plainCanonical(b) {
		return slices.Clone(b), nil
	}
	return wire.CanonicalJSON(b)
}

// Compare identical raw fields once on local copies. Everything else,
// including different spellings and all batches, retains the original
// canonical comparison and nesting depth.
func sameStep(a, b Step) bool {
	compared := func(x, y *json.RawMessage) {
		if bytes.Equal(*x, *y) && plainCanonical(*x) {
			*x = json.RawMessage("null")
			*y = *x
		}
	}
	compared(&a.Facts, &b.Facts)
	compared(&a.Random, &b.Random)
	compared(&a.Issued, &b.Issued)
	compared(&a.Projections, &b.Projections)
	return bytes.Equal(canonical(&a), canonical(&b))
}
