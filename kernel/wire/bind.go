package wire

import (
	"maps"
	"reflect"
	"slices"
)

// Bind only exact JSON names. A missing member differs from a member with
// null, even when both would otherwise yield a zero pointer in Go.
func bind(dst reflect.Value, src any) bool {
	if !dst.CanSet() {
		return false
	}
	switch dst.Kind() {
	case reflect.Struct:
		m, ok := src.(object)
		if !ok {
			return false
		}
		seen := 0
		for i := 0; i < dst.NumField(); i++ {
			key, opt := tag(dst.Type().Field(i))
			val, exists := m[key]
			if !exists && opt != "" {
				continue
			}
			if !exists || (val == nil && opt != "" && key != "cursor") || !bind(dst.Field(i), val) {
				return false
			}
			seen++
		}
		return seen == len(m)
	case reflect.Pointer:
		if src == nil {
			return true
		}
		ptr := reflect.New(dst.Type().Elem())
		if !bind(ptr.Elem(), src) {
			return false
		}
		dst.Set(ptr)
	case reflect.Array:
		// The inclusive receipt range is the only fixed-size wire array.
		a, ok := src.([]any)
		if !ok || len(a) != 2 || dst.Type() != reflect.TypeFor[[2]Pos]() {
			return false
		}
		first, okFirst := a[0].(int64)
		last, okLast := a[1].(int64)
		if !okFirst || !okLast {
			return false
		}
		dst.Set(reflect.ValueOf([2]Pos{first, last}))
	case reflect.Slice:
		a, ok := src.([]any)
		if !ok {
			return false
		}
		items := reflect.MakeSlice(dst.Type(), len(a), len(a))
		for i, v := range a {
			if !bind(items.Index(i), v) {
				return false
			}
		}
		dst.Set(items)
	case reflect.Map:
		m, ok := src.(object)
		if !ok || dst.Type().Key() != reflect.TypeFor[string]() {
			return false
		}
		items := reflect.MakeMapWithSize(dst.Type(), len(m))
		for _, k := range slices.Sorted(maps.Keys(m)) {
			el := reflect.New(dst.Type().Elem()).Elem()
			if !ValidID(k) || !bind(el, m[k]) {
				return false
			}
			items.SetMapIndex(reflect.ValueOf(k), el)
		}
		dst.Set(items)
	case reflect.Int, reflect.Int64:
		n, ok := src.(int64)
		if !ok || dst.OverflowInt(n) {
			return false
		}
		dst.SetInt(n)
	case reflect.Interface, reflect.Bool, reflect.String:
		if dst.Type() == reflect.TypeFor[Data]() {
			obj, _ := src.(object)
			src = result(obj)
			if src == nil {
				return false
			}
		} else if !scalar(src) || !reflect.TypeOf(src).AssignableTo(dst.Type()) {
			return false
		}
		dst.Set(reflect.ValueOf(src))
	case reflect.Invalid, reflect.Chan, reflect.Func, reflect.UnsafePointer, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128,
		reflect.Int8, reflect.Int16, reflect.Int32, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return false
	default:
		return false
	}
	return true
}
