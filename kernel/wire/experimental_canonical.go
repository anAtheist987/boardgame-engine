package wire

import (
	"reflect"
	"strings"
)

// Experimental. Implementing the method in a game cannot opt into it.
func persistent(t reflect.Type) bool {
	if t.PkgPath() != "bge.invalid/engine/toolkit/im" {
		return false
	}
	// A Go identifier cannot contain '['. Check the exact generic origin,
	// never the printed package qualifier, arguments or promoted methods.
	name, _, instantiated := strings.Cut(t.Name(), "[")
	return instantiated && (name == "Vec" || name == "Map" || name == "Set" || name == "Opt")
}

func (e encoder) persistentValue(dst []byte, v reflect.Value, depth int) ([]byte, error) {
	// Keep the interface local until the snapshot format is approved.
	// Package exports would also become part of the public wire facade.
	type CanonicalValuer interface{ CanonicalValue() any }
	x, ok := v.Interface().(CanonicalValuer)
	if !ok {
		return nil, invalid
	}
	return e.value(dst, reflect.ValueOf(x.CanonicalValue()), depth+1)
}
