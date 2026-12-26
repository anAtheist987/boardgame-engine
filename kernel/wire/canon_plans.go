package wire

import "reflect"

// Prototype only. An owner may share this read-only index across calls.
// A miss goes into that call's private map, never into the owner's set.
type planSet struct {
	entries map[reflect.Type][]fieldPlan
}

func newPlans(roots ...reflect.Type) planSet {
	p := planSet{entries: make(map[reflect.Type][]fieldPlan)}
	seen := make(map[reflect.Type]bool)
	var visit func(reflect.Type)
	visit = func(t reflect.Type) {
		if t == nil || seen[t] {
			return
		}
		seen[t] = true
		switch t.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			visit(t.Elem())
		case reflect.Struct:
			fields := plan(t)
			p.entries[t] = fields
			for _, f := range fields {
				visit(t.Field(f.index).Type)
			}
		}
	}
	for _, t := range roots {
		visit(t)
	}
	return p
}

func (p planSet) canonical(v any) ([]byte, error) {
	e := newEncoder()
	e.owned = p
	return e.value(nil, reflect.ValueOf(v), 0)
}
