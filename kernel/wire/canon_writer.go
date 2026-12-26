package wire

import (
	"reflect"
	"strconv"
)

// The generated code emits members in final order. A field error is sticky.
// At the depth boundary structure uses the general path, including for
// generated lists, so a boxed Number can still fit at the last level.
type structWriter struct {
	e            encoder
	dst          []byte
	depth, start int
	err          error
}

func (e encoder) writer(dst []byte, depth int) structWriter {
	return structWriter{e: e, dst: append(dst, '{'), depth: depth, start: len(dst) + 1}
}

func (w *structWriter) finish() []byte {
	if w.err != nil {
		return nil
	}
	return append(w.dst, '}')
}

func (w *structWriter) key(prefix string) {
	if len(w.dst) > w.start {
		w.dst = append(w.dst, ',')
	}
	w.dst = append(w.dst, prefix...)
}

func (w *structWriter) text(prefix, x string) {
	if w.err != nil {
		return
	}
	w.key(prefix)
	w.dst, w.err = quote(w.dst, x)
}

func (w *structWriter) number(prefix string, n int64) {
	if w.err != nil {
		return
	}
	if n < -MaxInt || n > MaxInt {
		w.err = invalid
		return
	}
	w.key(prefix)
	w.dst = strconv.AppendInt(w.dst, n, 10)
}

func (w *structWriter) boolean(prefix string, x bool) {
	if w.err != nil {
		return
	}
	w.key(prefix)
	w.dst = strconv.AppendBool(w.dst, x)
}

func (w *structWriter) fields(prefix string, x Fields) {
	if w.err != nil {
		return
	}
	w.key(prefix)
	w.dst, w.err = w.e.object(w.dst, x, w.depth+3, true)
}

func (w *structWriter) field(prefix string, x reflect.Value) {
	if w.err != nil {
		return
	}
	w.key(prefix)
	if x.Kind() == reflect.Interface {
		x = x.Elem()
	}
	w.dst, w.err = w.e.boxed(w.dst, x, w.depth+2)
}

func (w *structWriter) request(r *Request, key, prefix, opt string, x reflect.Value) {
	if val, ok := requestField(r, key, x, omitted(x, opt)); ok {
		w.field(prefix, val)
	}
}

// Typed iteration avoids boxing every element of an addressable DTO slice.
func writeRows[T any](e encoder, dst []byte, rows []T, depth int, encode func(*structWriter, T)) []byte {
	dst = append(dst, '[')
	start := len(dst)
	var w structWriter
	for i, row := range rows {
		if i > 0 {
			dst = append(dst, ',')
		}
		if i == 1 && len(rows) >= 8 {
			dst = growRows(dst, start, len(rows))
		}
		w = e.writer(dst, depth+1)
		encode(&w, row)
		dst = w.finish()
		if dst == nil {
			return nil
		}
	}
	return append(dst, ']')
}
