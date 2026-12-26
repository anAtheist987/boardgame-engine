package game

import (
	"errors"
	"slices"

	"bge.invalid/engine/wire"
)

// Shape permits exactly these fields for an event, entity or panel. A
// declaration without fields permits only the empty set. Use a custom Allow
// for dependencies between fields. The kernel separately checks wire values.
type Shape struct {
	Namespace, Kind string
	Fields          []Field
}

// Field checks one scalar whenever present, including optional fields.
type Field struct {
	Name     string
	Check    func(wire.Scalar) bool
	Optional bool
}

func compileShapes(shapes []Shape) (func(string, string, wire.Fields) bool, error) {
	type key struct{ namespace, kind string }
	index := make(map[key][]Field, len(shapes))
	for _, shape := range shapes {
		k := key{shape.Namespace, shape.Kind}
		_, duplicate := index[k]
		if duplicate || !wire.ValidID(k.kind) || k.namespace != "entity" && k.namespace != "panel" && k.namespace != "event" {
			return nil, errors.New("game: invalid or duplicate shape")
		}
		seen := make(map[string]bool)
		for _, f := range shape.Fields {
			if f.Check == nil || !wire.ValidID(f.Name) || seen[f.Name] {
				return nil, errors.New("game: invalid or duplicate field")
			}
			seen[f.Name] = true
		}
		index[k] = slices.Clone(shape.Fields)
	}
	return func(ns, kind string, fields wire.Fields) bool {
		decl, ok := index[key{ns, kind}]
		if !ok {
			return false
		}
		n := 0
		for _, f := range decl {
			value, present := fields[f.Name]
			if !present && f.Optional {
				continue
			}
			if !present || !f.Check(value) {
				return false
			}
			n++
		}
		return n == len(fields)
	}, nil
}
