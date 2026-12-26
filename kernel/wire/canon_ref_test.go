// Frozen dbf2424d canon.go. Only function identifiers have the ref prefix.
package wire

import (
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// CanonicalJSON canonicalizes one JSON value. Only DecodeRequest supplies
// protocol defaults for packets passed as raw JSON.
func refCanonicalJSON(packet []byte) ([]byte, error) {
	v, err := parse(packet)
	if err != nil {
		return nil, invalid
	}
	return refCanonical(v)
}

// Canonical encodes UTF-8 without a trailing LF. Nil maps and slices in DTOs
// represent empty collections. A nil pointer represents null unless omitted.
func refCanonical(v any) ([]byte, error) {
	return refappendValue(nil, reflect.ValueOf(v), 0)
}

func refquote(dst []byte, s string) ([]byte, error) {
	if !utf8.ValidString(s) {
		return nil, invalid
	}
	const hex = "0123456789abcdef"
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c > 31 && c != '"' && c != '\\' {
			continue
		}
		dst = append(dst, s[start:i]...)
		if c < 32 {
			dst = append(dst, '\\', 'u', '0', '0', hex[c>>4], hex[c&15])
		} else {
			dst = append(dst, '\\', c)
		}
		start = i + 1
	}
	dst = append(dst, s[start:]...)
	return append(dst, '"'), nil
}

func reftag(f reflect.StructField) (name, option string) {
	if !f.IsExported() {
		return "-", ""
	}
	name, option, _ = strings.Cut(f.Tag.Get("json"), ",")
	if name == "" {
		name = f.Name
	}
	return name, option
}

func refomitted(v reflect.Value, option string) bool {
	switch v.Kind() {
	case reflect.Map, reflect.Slice, reflect.Array, reflect.String:
		return option == "omitempty" && v.Len() == 0 || option == "omitzero" && v.IsZero()
	case reflect.Struct:
		return option == "omitzero" && v.IsZero()
	case reflect.Bool, reflect.Interface, reflect.Pointer, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return (option == "omitempty" || option == "omitzero") && v.IsZero()
	case reflect.Invalid, reflect.Chan, reflect.Func, reflect.UnsafePointer, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
		return false // Never hide unsupported values from appendValue.
	}
	return false
}

func refmembers(v reflect.Value) (object, error) {
	m := object{}
	t := v.Type()
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		key, opt := reftag(t.Field(i))
		if key == "-" || refomitted(f, opt) {
			continue
		}
		if _, exists := m[key]; exists {
			return nil, invalid
		}
		m[key] = f.Interface()
	}
	valid := true
	switch x := v.Interface().(type) {
	case Request:
		defaults(m)
	case Config:
		valid = ValidFields(x.Variants)
	case Entity:
		valid = ValidFields(x.Facets)
	case Panel:
		valid = ValidFields(x.Props)
	case VisibleEvent:
		valid = ValidFields(x.Fields)
	case ChainStep:
		valid = ValidFields(x.Before) && ValidFields(x.After)
	case Order:
		valid = scalar(x.Value)
	case Response:
		valid = x.validEnvelope()
	}
	if !valid {
		return nil, invalid
	}
	return m, nil
}

func refappendValue(dst []byte, v reflect.Value, depth int) ([]byte, error) {
	// Reserve a bounded stack even for cyclic caller-owned Go values.
	if depth > 10000 {
		return nil, invalid
	}
	if v.IsValid() {
		switch n := v.Interface().(type) {
		case json.Number:
			if _, err := integer(string(n)); err != nil {
				return nil, invalid
			}
			return append(dst, n...), nil
		case json.RawMessage:
			x, err := parse(n)
			if err != nil {
				return nil, invalid
			}
			return refappendValue(dst, reflect.ValueOf(x), depth+1)
		}
	}
	switch v.Kind() {
	case reflect.Invalid:
		return append(dst, "null"...), nil
	case reflect.Chan, reflect.Func, reflect.UnsafePointer, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
		return nil, invalid
	case reflect.Pointer, reflect.Interface:
		return refappendValue(dst, v.Elem(), depth+1)
	case reflect.Bool:
		return strconv.AppendBool(dst, v.Bool()), nil
	case reflect.String:
		return refquote(dst, v.String())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n := v.Int()
		if n < -MaxInt || n > MaxInt {
			return nil, invalid
		}
		return strconv.AppendInt(dst, n, 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if v.Uint() > MaxInt {
			return nil, invalid
		}
		return strconv.AppendUint(dst, v.Uint(), 10), nil
	case reflect.Struct:
		m, err := refmembers(v)
		if err != nil {
			return nil, invalid
		}
		return refappendValue(dst, reflect.ValueOf(m), depth+1)
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return nil, invalid
		}
		keys := v.MapKeys()
		slices.SortFunc(keys, func(a, b reflect.Value) int { return strings.Compare(a.String(), b.String()) })
		dst = append(dst, '{')
		for i, k := range keys {
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			dst, err = refquote(dst, k.String())
			if err != nil {
				return nil, invalid
			}
			dst, err = refappendValue(append(dst, ':'), v.MapIndex(k), depth+1)
			if err != nil {
				return nil, invalid
			}
		}
		return append(dst, '}'), nil
	case reflect.Slice, reflect.Array:
		dst = append(dst, '[')
		for i := 0; i < v.Len(); i++ {
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			dst, err = refappendValue(dst, v.Index(i), depth+1)
			if err != nil {
				return nil, invalid
			}
		}
		return append(dst, ']'), nil
	}
	return nil, invalid
}
