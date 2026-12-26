package wire

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// CanonicalJSON canonicalizes one JSON value. Only DecodeRequest supplies
// protocol defaults for packets passed as raw JSON.
func CanonicalJSON(packet []byte) ([]byte, error) {
	// The decoder produces only primitives, maps and slices.
	return encoder{}.raw(nil, packet, 0)
}

// Canonical encodes UTF-8 without a trailing LF. Nil maps and slices in DTOs
// represent empty collections. A nil pointer represents null unless omitted.
func Canonical(v any) ([]byte, error) {
	if raw, ok := v.(json.RawMessage); ok {
		return encoder{}.raw(nil, raw, 1)
	}
	return newEncoder().value(nil, reflect.ValueOf(v), 0)
}

func quote(dst []byte, s string) ([]byte, error) {
	const hex = "0123456789abcdef"
	dst = append(dst, '"')
	start := 0
	ascii := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= utf8.RuneSelf {
			ascii = false
			continue
		}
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
	if !ascii && !utf8.ValidString(s) {
		return nil, invalid
	}
	dst = append(dst, s[start:]...)
	return append(dst, '"'), nil
}

func tag(f reflect.StructField) (name, option string) {
	if !f.IsExported() {
		return "-", ""
	}
	name, option, _ = strings.Cut(f.Tag.Get("json"), ",")
	if name == "" {
		name = f.Name
	}
	return name, option
}

func omitted(v reflect.Value, option string) bool {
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
		return false // Never hide unsupported values from the encoder.
	}
	return false
}

const maxDepth = 10000

// Plans belong to a single encoding. They contain only type metadata, never
// a reflect.Value or a reference to the input. Build lazily for recursive types.
type encoder struct {
	local       map[reflect.Type][]fieldPlan
	owned       planSet
	reflectOnly bool
}

func newEncoder() encoder {
	return encoder{local: make(map[reflect.Type][]fieldPlan)}
}

type fieldPlan struct {
	index        int
	name, option string
	prefix       []byte
	kind         reflect.Kind
}

func plan(t reflect.Type) []fieldPlan {
	fields := make([]fieldPlan, 0, t.NumField())
	validateFields := t == reflect.TypeFor[Config]() || t == reflect.TypeFor[Entity]() ||
		t == reflect.TypeFor[Panel]() || t == reflect.TypeFor[VisibleEvent]() || t == reflect.TypeFor[ChainStep]()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, opt := tag(f)
		if name == "-" {
			continue
		}
		// An invalid key is harmless if this field is omitted.
		prefix, err := quote(make([]byte, 0, len(name)+3), name)
		if err == nil {
			prefix = append(prefix, ':')
		}
		kind := f.Type.Kind()
		if (kind == reflect.Map && !(validateFields && f.Type == reflect.TypeFor[Fields]())) ||
			f.Type == reflect.TypeFor[json.Number]() || t == reflect.TypeFor[Request]() {
			kind = reflect.Invalid // use the dynamic path, including default replacements
		}
		fields = append(fields, fieldPlan{i, name, opt, prefix, kind})
	}
	slices.SortFunc(fields, func(a, b fieldPlan) int { return strings.Compare(a.name, b.name) })
	return fields
}

// Match defaults in request.go, including the by-value Policy replacement.
// Only omitted values and policy can be changed by typed request defaults.
func requestField(r *Request, key string, x reflect.Value, skip bool) (reflect.Value, bool) {
	if !skip {
		if key == "policy" && r.Cmd == "table" && r.Op == "configure" && r.Policy.Level == "" {
			p := *r.Policy
			p.Level = "L2"
			return reflect.ValueOf(p), true
		}
		return x, true
	}
	switch key {
	case "path":
		return x, r.Cmd == "expand"
	case "cursor":
		return reflect.Value{}, r.Cmd == "expand"
	case "after":
		return reflect.ValueOf(int64(0)), r.Cmd == "log"
	case "limit":
		return reflect.ValueOf(int64(50)), r.Cmd == "log"
	case "regex":
		return x, r.Cmd == "rule" && r.Grep != nil
	}
	return x, false
}

func (e encoder) structure(dst []byte, v reflect.Value, depth int) ([]byte, error) {
	// The reference traverses a synthetic map at depth+1 and a boxed
	// interface at depth+2, even for concrete struct fields.
	if depth >= maxDepth {
		return nil, invalid
	}
	t := v.Type()
	fields, ok := e.owned.entries[t]
	if !ok {
		fields, ok = e.local[t]
	}
	if !ok {
		// Once a fallback plan exists, don't re-box subsequent rows
		// for the type switch. Near the limit use exact boxed depths.
		if !e.reflectOnly && depth+3 <= maxDepth {
			if out, generated := e.generated(dst, v, depth); generated {
				if out == nil {
					return nil, invalid
				}
				return out, nil
			}
		}
		fields = plan(t)
		e.local[t] = fields
	}
	var req *Request
	switch t {
	case reflect.TypeFor[Request]():
		r := v.Interface().(Request)
		req = &r
	case reflect.TypeFor[Order]():
		if !scalar(v.Interface().(Order).Value) {
			return nil, invalid
		}
	case reflect.TypeFor[Response]():
		if !v.Interface().(Response).validEnvelope() {
			return nil, invalid
		}
	}
	dst = append(dst, '{')
	last := ""
	for i := range fields {
		f := &fields[i]
		x := v.Field(f.index)
		skip := f.option != "" && omitted(x, f.option)
		if req != nil && (skip || f.name == "policy") {
			var present bool
			x, present = requestField(req, f.name, x, skip)
			if !present {
				continue
			}
		} else if skip {
			continue
		}
		if f.prefix == nil || f.name == last {
			return nil, invalid
		}
		if last != "" {
			dst = append(dst, ',')
		}
		last = f.name
		dst = append(dst, f.prefix...)
		var err error
		kind := f.kind
		if depth+3 > maxDepth {
			kind = reflect.Invalid // a boxed Number at depth+2 can still fit
		}
		switch kind {
		case reflect.String:
			dst, err = quote(dst, x.String())
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			n := x.Int()
			if n < -MaxInt || n > MaxInt {
				return nil, invalid
			}
			dst = strconv.AppendInt(dst, n, 10)
		case reflect.Bool:
			dst = strconv.AppendBool(dst, x.Bool())
		case reflect.Map:
			dst, err = e.object(dst, x.Interface().(Fields), depth+3, true)
		default:
			if x.Kind() == reflect.Interface {
				x = x.Elem()
			}
			dst, err = e.boxed(dst, x, depth+2)
		}
		if err != nil {
			return nil, invalid
		}
	}
	return append(dst, '}'), nil
}

// The old type switch saw the dynamic value *before* unwrapping
// an interface. RawMessage and Number therefore consume one less level.
func (e encoder) boxed(dst []byte, v reflect.Value, depth int) ([]byte, error) {
	if v.Kind() == reflect.Slice && v.Type() == reflect.TypeFor[json.RawMessage]() ||
		v.Kind() == reflect.String && v.Type() == reflect.TypeFor[json.Number]() {
		return e.value(dst, v, depth)
	}
	return e.value(dst, v, depth+1)
}

func (e encoder) object(dst []byte, m object, depth int, validate bool) ([]byte, error) {
	if depth > maxDepth {
		return nil, invalid
	}
	if len(m) == 0 {
		return append(dst, '{', '}'), nil
	}
	dst = append(dst, '{')
	// On tiny maps the iterator's fixed setup costs more allocations
	// than MapKeys. Look up values directly in either case.
	var small []reflect.Value
	var keys []string
	if len(m) <= 2 {
		v := reflect.ValueOf(m)
		names := v.MapKeys()
		slices.SortFunc(names, func(a, b reflect.Value) int { return strings.Compare(a.String(), b.String()) })
		small = names
	} else {
		keys = slices.Sorted(maps.Keys(m))
	}
	for i := 0; i < len(m); i++ {
		var k string
		if small != nil {
			k = small[i].String()
		} else {
			k = keys[i]
		}
		if i > 0 {
			dst = append(dst, ',')
		}
		x := m[k]
		var err error
		if validate {
			// A Fields scalar always passes through a boxed interface.
			if !ValidID(k) || depth+2 > maxDepth {
				return nil, invalid
			}
			dst = append(dst, '"')
			dst = append(dst, k...)
			dst = append(dst, '"', ':')
			switch x := x.(type) {
			case string:
				dst, err = quote(dst, x)
			case bool:
				dst = strconv.AppendBool(dst, x)
			default:
				if !scalarInt(x) {
					return nil, invalid
				}
				dst = strconv.AppendInt(dst, reflect.ValueOf(x).Int(), 10)
			}
		} else {
			dst, err = quote(dst, k)
			if err != nil {
				return nil, invalid
			}
			dst, err = e.boxed(append(dst, ':'), reflect.ValueOf(x), depth+1)
		}
		if err != nil {
			return nil, invalid
		}
	}
	return append(dst, '}'), nil
}

func (e encoder) mapping(dst []byte, v reflect.Value, depth int) ([]byte, error) {
	if v.Type() == reflect.TypeFor[object]() {
		return e.object(dst, v.Interface().(object), depth, false)
	}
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
		dst, err = quote(dst, k.String())
		if err != nil {
			return nil, invalid
		}
		dst, err = e.value(append(dst, ':'), v.MapIndex(k), depth+1)
		if err != nil {
			return nil, invalid
		}
	}
	return append(dst, '}'), nil
}

func (e encoder) value(dst []byte, v reflect.Value, depth int) ([]byte, error) {
	if depth > maxDepth {
		return nil, invalid
	}
	switch v.Kind() {
	case reflect.Invalid:
		return append(dst, "null"...), nil
	case reflect.Interface:
		return e.boxed(dst, v.Elem(), depth)
	case reflect.Pointer:
		return e.value(dst, v.Elem(), depth+1)
	case reflect.Bool:
		return strconv.AppendBool(dst, v.Bool()), nil
	case reflect.String:
		if v.Type() == reflect.TypeFor[json.Number]() {
			s := v.String()
			if !canonicalNumber(s) {
				return nil, invalid
			}
			return append(dst, s...), nil
		}
		return quote(dst, v.String())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n := v.Int()
		if n < -MaxInt || n > MaxInt {
			return nil, invalid
		}
		return strconv.AppendInt(dst, n, 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n := v.Uint()
		if n > MaxInt {
			return nil, invalid
		}
		return strconv.AppendUint(dst, n, 10), nil
	case reflect.Struct:
		// Shared entry for generated fields, owned plans and per-call plans.
		if persistent(v.Type()) {
			return e.persistentValue(dst, v, depth)
		}
		return e.structure(dst, v, depth)
	case reflect.Map:
		return e.mapping(dst, v, depth)
	case reflect.Slice, reflect.Array:
		if v.Type() == reflect.TypeFor[json.RawMessage]() {
			return e.raw(dst, v.Bytes(), depth+1)
		}
		if !e.reflectOnly && depth+4 <= maxDepth && v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Struct && v.Type().Elem().PkgPath() == reflect.TypeFor[Request]().PkgPath() {
			if out, ok := e.generatedList(dst, v.Interface(), depth); ok {
				if out == nil {
					return nil, invalid
				}
				return out, nil
			}
		}
		dst = append(dst, '[')
		start := len(dst)
		for i, n := 0, v.Len(); i < n; i++ {
			if i > 0 {
				dst = append(dst, ',')
			}
			// Long ID lists grow with the journal. Use the same bounded
			// hint as struct rows, leaving all element validation below.
			if i == 1 && n >= 8 {
				switch v.Type().Elem().Kind() {
				case reflect.Struct, reflect.String:
					dst = growRows(dst, start, n)
				}
			}
			var err error
			dst, err = e.value(dst, v.Index(i), depth+1)
			if err != nil {
				return nil, invalid
			}
		}
		return append(dst, ']'), nil
	}
	return nil, invalid
}

func growRows(dst []byte, start, n int) []byte {
	sample := len(dst) - start
	size := min(sample+sample/8, 1024)
	return slices.Grow(dst, min(n-1, (256<<10)/size)*size)
}
